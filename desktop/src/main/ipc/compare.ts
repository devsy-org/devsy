import { mkdirSync, readFileSync } from "node:fs"
import { join } from "node:path"
import { app, dialog, ipcMain } from "electron"
import type {
  CompareCheckRequest,
  CompareMatrixRequest,
  CompareMatrixResult,
  CompareMatrixTarget,
  CompareStartRequest,
  Comparison,
} from "../../shared/compare.js"
import {
  compareCandidateIds,
  MAX_COMPARE_PROVIDERS,
  validateCompareName,
} from "../../shared/compare.js"
import { trackEvent } from "../analytics.js"
import { lastLogMessage } from "../cli.js"
import { validateComparePlan } from "./compare-plan.js"
import type { IpcDependencies } from "./dependencies.js"

function processAlive(pid: number | undefined): boolean {
  if (!pid) return false
  try {
    process.kill(pid, 0)
    return true
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === "EPERM"
  }
}

function withRunning(comparison: Comparison): Comparison {
  return { ...comparison, running: processAlive(comparison.pid) }
}

const ID_PATTERN = /^[a-z0-9][a-z0-9-]*$/

function id(value: unknown): string {
  if (typeof value !== "string" || !ID_PATTERN.test(value))
    throw new Error("That name is not valid.")
  return value
}

function treeFlag(tree: unknown): string {
  if (typeof tree !== "string" || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(tree))
    throw new Error("Review the saved change before keeping it.")
  return `--require-tree=${tree}`
}

export function compareRunArgs(request: CompareStartRequest): string[] {
  const invalid = validateCompareName(request.name)
  if (invalid) throw new Error(invalid)
  const args = [
    "agent",
    "compare",
    "run",
    request.name,
    "--source",
    request.source,
    "--task",
    request.task,
    "--tries",
    String(request.tries),
  ]
  if (request.context) args.push("--context", request.context)
  if (request.provider) args.push("--provider", request.provider)
  for (const agent of request.agents) args.push("--agent", agent)
  for (const [candidate, provider] of Object.entries(
    request.candidateProviders ?? {},
  ))
    args.push("--candidate-provider", `${candidate}=${provider}`)
  if (request.testCommand) args.push("--test-cmd", request.testCommand)
  if (request.includeUncommitted) args.push("--include-uncommitted")
  return args
}

const LIST_TIMEOUT_MS = 30_000

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

function failure(log: string): string {
  try {
    const tail = readFileSync(log, "utf8").trim().split("\n").slice(-5)
    return lastLogMessage(tail) || "The comparison did not start."
  } catch {
    return "The comparison did not start."
  }
}

function matrixArgs(request: CompareMatrixRequest): string[] {
  const { providers, command } = request
  if (
    !Array.isArray(providers) ||
    !providers.length ||
    providers.length > MAX_COMPARE_PROVIDERS
  )
    throw new Error(`Choose between 1 and ${MAX_COMPARE_PROVIDERS} providers.`)
  if (
    new Set(providers).size !== providers.length ||
    providers.some(
      (name) => typeof name !== "string" || !/^[a-z0-9-]{1,32}$/.test(name),
    )
  )
    throw new Error("Choose distinct, valid providers.")
  if (typeof command !== "string" || !command.trim())
    throw new Error("Enter a test command.")
  return [
    "agent",
    "compare",
    "matrix",
    id(request.name),
    id(request.candidate),
    treeFlag(request.tree),
    `--test-cmd=${command}`,
    "--result-format=json",
    "--context",
    request.context,
    ...providers.map((name) => `--target-provider=${name}`),
  ]
}

function validMatrixOutcome(value: Partial<CompareMatrixTarget>): boolean {
  const { phase, outcome, reason, cleanup_failed: cleanup } = value
  if (outcome === undefined)
    return phase === undefined && reason === undefined && cleanup === undefined
  if (
    typeof cleanup !== "boolean" ||
    value.passed !== (outcome === "passed" && !cleanup)
  )
    return false
  const interrupted = reason === "canceled" || reason === "timed_out"
  if (!value.ran)
    return (
      phase === "preparation" &&
      outcome === "not_run" &&
      (interrupted || reason === "preparation_failed")
    )
  if (phase !== "command") return false
  if (outcome === "passed") return reason === undefined
  return outcome === "failed" && (interrupted || reason === "command_failed")
}

function isMatrixTarget(
  target: unknown,
  provider: string,
): target is CompareMatrixTarget {
  const value = target as Partial<CompareMatrixTarget> | null
  return (
    value?.provider === provider &&
    typeof value.ran === "boolean" &&
    typeof value.passed === "boolean" &&
    (value.ran || !value.passed) &&
    validMatrixOutcome(value)
  )
}

const MAX_MATRIX_REPORT_LENGTH = 16_384

function matrixReport(
  stdout: string,
  code: number,
  request: CompareMatrixRequest,
): CompareMatrixResult {
  if (stdout.length > MAX_MATRIX_REPORT_LENGTH)
    throw new Error("The recheck report is too large.")
  const result = JSON.parse(stdout) as CompareMatrixResult | null
  if (
    result?.comparison !== request.name ||
    result.candidate !== request.candidate ||
    result.tree !== request.tree ||
    typeof result.passed !== "boolean" ||
    code < 0 ||
    result.passed !== (code === 0) ||
    !Array.isArray(result.targets) ||
    result.targets.length !== request.providers.length ||
    !result.targets.every((target, index) =>
      isMatrixTarget(target, request.providers[index]),
    ) ||
    (result.passed && !result.targets.every((target) => target.passed))
  )
    throw new Error("The recheck report does not match the request.")
  return result
}

function runMatrix(
  { cli, state }: IpcDependencies,
  request: CompareMatrixRequest,
): Promise<CompareMatrixResult> {
  const args = matrixArgs(request)
  const profileError = "The active profile changed. Review the change again."
  if (request.context !== state.currentContext()) throw new Error(profileError)
  const { promise, resolve, reject } =
    Promise.withResolvers<CompareMatrixResult>()
  let stdout = ""
  void cli
    .runStreaming(
      args,
      (line, stream) => {
        if (stream === "stdout" && stdout.length <= MAX_MATRIX_REPORT_LENGTH) {
          stdout += `${line.slice(0, MAX_MATRIX_REPORT_LENGTH - stdout.length + 1)}\n`
        }
      },
      (code, error) => {
        if (request.context !== state.currentContext()) {
          reject(new Error(profileError))
          return
        }
        try {
          resolve(matrixReport(stdout, code, request))
        } catch {
          reject(
            new Error(
              !stdout && error?.message
                ? error.message
                : "No valid recheck report was returned.",
            ),
          )
        }
      },
    )
    .catch(reject)
  return promise
}

export function registerCompareIpc(deps: IpcDependencies): void {
  const { cli, getMainWindow, state } = deps
  const checkContext = (context: string | undefined): void => {
    if (context && context !== state.currentContext())
      throw new Error(
        "The active profile changed. Try again in the current profile.",
      )
  }

  const logPath = (name: string): string => {
    const dir = join(app.getPath("userData"), "comparisons")
    mkdirSync(dir, { recursive: true })
    return join(dir, `${name}.log`)
  }

  const saved = async ({
    name,
    context,
  }: CompareStartRequest): Promise<boolean> => {
    try {
      await cli.run<Comparison>([
        "agent",
        "compare",
        "status",
        name,
        ...(context ? ["--context", context] : []),
      ])
      return true
    } catch {
      return false
    }
  }

  const untilSaved = async (
    request: CompareStartRequest,
    pid: number,
  ): Promise<void> => {
    for (let attempt = 0; attempt < 120; attempt++) {
      if (await saved(request)) return
      if (!alive(pid)) {
        if (await saved(request)) return
        throw new Error(failure(logPath(request.name)))
      }
      await new Promise((resolve) => setTimeout(resolve, 500))
    }
    throw new Error(
      "The comparison has not started yet. Check the list in a moment.",
    )
  }

  ipcMain.handle("compare_list", async () => {
    const all = await cli.run<Comparison[]>(["agent", "compare", "status"], {
      signal: AbortSignal.timeout(LIST_TIMEOUT_MS),
    })
    return (all ?? []).map(withRunning)
  })

  ipcMain.handle("compare_status", async (_event, args: { name: string }) => {
    return withRunning(
      await cli.run<Comparison>(["agent", "compare", "status", id(args.name)]),
    )
  })

  ipcMain.handle("compare_log", (_event, args: { name: string }) => {
    try {
      return readFileSync(logPath(id(args.name)), "utf8").slice(-20_000)
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return ""
      throw error
    }
  })

  ipcMain.handle(
    "compare_diff",
    async (
      _event,
      args: { name: string; candidate: string; other?: string; tree?: string },
    ) => {
      return cli.runRaw([
        "agent",
        "compare",
        "diff",
        id(args.name),
        id(args.candidate),
        ...(args.other ? [id(args.other)] : []),
        ...(args.tree === undefined ? [] : [treeFlag(args.tree)]),
      ])
    },
  )

  ipcMain.handle(
    "compare_check",
    async (_event, request: CompareCheckRequest) => {
      const name = id(request.name)
      const candidate = id(request.candidate)
      const provider = request.provider
      if (typeof provider !== "string" || !/^[a-z0-9-]{1,32}$/.test(provider))
        throw new Error("Choose a valid provider.")
      const guard = treeFlag(request.tree)
      if (typeof request.command !== "string" || !request.command.trim())
        throw new Error("Enter a test command.")
      const result = await cli.run<unknown>([
        "agent",
        "compare",
        "check",
        name,
        candidate,
        `--test-cmd=${request.command}`,
        `--provider=${provider}`,
        guard,
        "--result-format=json",
      ])
      if (!result || typeof result !== "object" || Array.isArray(result))
        throw new Error("Invalid check result.")
      const value = result as Record<string, unknown>
      if (
        value.comparison !== name ||
        value.candidate !== candidate ||
        value.tree !== request.tree ||
        value.provider !== provider ||
        typeof value.passed !== "boolean"
      )
        throw new Error("The check result does not match the selected change.")
      return {
        comparison: name,
        candidate,
        tree: request.tree,
        provider,
        passed: value.passed,
      }
    },
  )

  ipcMain.handle(
    "compare_matrix",
    async (_event, request: CompareMatrixRequest) => runMatrix(deps, request),
  )

  ipcMain.handle(
    "compare_plan",
    async (_event, request: CompareStartRequest) => {
      checkContext(request.context)
      const args = compareRunArgs(request)
      args.splice(3, 0, "--dry-run", "--result-format=json")
      const plan = await cli.run<unknown>(args, {
        signal: AbortSignal.timeout(LIST_TIMEOUT_MS),
        allowUnlockPrompt: false,
      })
      checkContext(request.context)
      return validateComparePlan(plan, request)
    },
  )

  ipcMain.handle(
    "compare_start",
    async (_event, request: CompareStartRequest) => {
      const args = compareRunArgs(request)
      const candidates = compareCandidateIds(request.agents, request.tries)
      if (
        Object.entries(request.candidateProviders ?? {}).some(
          ([candidate, provider]) =>
            !candidates.includes(candidate) || !provider,
        )
      )
        throw new Error("Choose a valid provider for each candidate.")
      checkContext(request.context)
      if (await saved(request))
        throw new Error("A comparison with that name already exists.")
      checkContext(request.context)
      trackEvent("compare_start", {
        agents: request.agents.length,
        tries: request.tries,
      })
      let pid: number
      try {
        pid = await cli.startDetached(args, logPath(request.name))
      } catch (error) {
        if (await saved(request)) return
        throw error
      }
      await untilSaved(request, pid)
    },
  )

  ipcMain.handle(
    "compare_resume",
    async (_event, args: { name: string; retryFailed?: boolean }) => {
      await cli.startDetached(
        [
          "agent",
          "compare",
          "run",
          id(args.name),
          ...(args.retryFailed ? ["--retry-failed"] : []),
        ],
        logPath(id(args.name)),
      )
    },
  )

  ipcMain.handle(
    "compare_keep",
    async (_event, args: { name: string; candidate: string; tree: string }) => {
      const tree = treeFlag(args.tree)
      trackEvent("compare_keep", {})
      await cli.runRaw([
        "agent",
        "compare",
        "keep",
        id(args.name),
        id(args.candidate),
        tree,
      ])
    },
  )

  ipcMain.handle(
    "compare_answer",
    async (_event, args: { name: string; candidate: string; text: string }) => {
      await cli.startDetached(
        [
          "agent",
          "compare",
          "answer",
          id(args.name),
          id(args.candidate),
          args.text.startsWith("-") ? ` ${args.text}` : args.text,
        ],
        logPath(id(args.name)),
      )
    },
  )

  ipcMain.handle("compare_cancel", async (_event, args: { name: string }) => {
    await cli.runRaw(["agent", "compare", "stop", id(args.name)])
  })

  ipcMain.handle(
    "compare_delete",
    async (_event, args: { name: string; force?: boolean }) => {
      await cli.runRaw([
        "agent",
        "compare",
        "delete",
        id(args.name),
        ...(args.force ? ["--force"] : []),
      ])
    },
  )

  ipcMain.handle("compare_pick_repository", async () => {
    const win = getMainWindow()
    if (!win) return undefined
    const result = await dialog.showOpenDialog(win, {
      title: "Choose a git repository",
      properties: ["openDirectory"],
    })
    return result.canceled ? undefined : result.filePaths[0]
  })
}
