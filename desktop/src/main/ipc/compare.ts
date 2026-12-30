import { mkdirSync, readFileSync } from "node:fs"
import { join } from "node:path"
import { app, dialog, ipcMain } from "electron"
import type {
  CompareCheckRequest,
  CompareStartRequest,
  Comparison,
} from "../../shared/compare.js"
import {
  compareCandidateIds,
  validateCompareName,
} from "../../shared/compare.js"
import { trackEvent } from "../analytics.js"
import { lastLogMessage } from "../cli.js"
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

export function registerCompareIpc(deps: IpcDependencies): void {
  const { cli, getMainWindow } = deps

  const logPath = (name: string): string => {
    const dir = join(app.getPath("userData"), "comparisons")
    mkdirSync(dir, { recursive: true })
    return join(dir, `${name}.log`)
  }

  const saved = async (name: string): Promise<boolean> => {
    try {
      await cli.run<Comparison>(["agent", "compare", "status", name])
      return true
    } catch {
      return false
    }
  }

  const untilSaved = async (name: string, pid: number): Promise<void> => {
    for (let attempt = 0; attempt < 120; attempt++) {
      if (await saved(name)) return
      if (!alive(pid)) {
        if (await saved(name)) return
        throw new Error(failure(logPath(name)))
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
    "compare_start",
    async (_event, request: CompareStartRequest) => {
      const invalid = validateCompareName(request.name)
      if (invalid) throw new Error(invalid)
      const candidates = compareCandidateIds(request.agents, request.tries)
      if (
        Object.entries(request.candidateProviders ?? {}).some(
          ([candidate, provider]) =>
            !candidates.includes(candidate) || !provider,
        )
      )
        throw new Error("Choose a valid provider for each candidate.")
      if (await saved(request.name))
        throw new Error("A comparison with that name already exists.")
      trackEvent("compare_start", {
        agents: request.agents.length,
        tries: request.tries,
      })
      let pid: number
      try {
        pid = await cli.startDetached(
          compareRunArgs(request),
          logPath(request.name),
        )
      } catch (error) {
        if (await saved(request.name)) return
        throw error
      }
      await untilSaved(request.name, pid)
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
