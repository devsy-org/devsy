import { mkdirSync } from "node:fs"
import { join } from "node:path"
import { app, dialog, ipcMain } from "electron"
import type { CompareStartRequest, Comparison } from "../../shared/compare.js"
import { validateCompareName } from "../../shared/compare.js"
import { trackEvent } from "../analytics.js"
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

export function compareRunArgs(request: CompareStartRequest): string[] {
  const args = [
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
  for (const agent of request.agents) args.push("--agent", agent)
  if (request.testCommand) args.push("--test-cmd", request.testCommand)
  if (request.includeUncommitted) args.push("--include-uncommitted")
  return args
}

export function registerCompareIpc(deps: IpcDependencies): void {
  const { cli, getMainWindow } = deps

  const logPath = (name: string): string => {
    const dir = join(app.getPath("userData"), "comparisons")
    mkdirSync(dir, { recursive: true })
    return join(dir, `${name}.log`)
  }

  const untilSaved = async (name: string): Promise<void> => {
    for (let attempt = 0; attempt < 20; attempt++) {
      try {
        await cli.run<Comparison>(["compare", "status", name])
        return
      } catch {
        await new Promise((resolve) => setTimeout(resolve, 500))
      }
    }
  }

  ipcMain.handle("compare_list", async () => {
    const all = await cli.run<Comparison[]>(["compare", "status"])
    return (all ?? []).map(withRunning)
  })

  ipcMain.handle("compare_status", async (_event, args: { name: string }) => {
    return withRunning(
      await cli.run<Comparison>(["compare", "status", args.name]),
    )
  })

  ipcMain.handle(
    "compare_diff",
    async (
      _event,
      args: { name: string; candidate: string; other?: string },
    ) => {
      return cli.runRaw([
        "compare",
        "diff",
        args.name,
        args.candidate,
        ...(args.other ? [args.other] : []),
      ])
    },
  )

  ipcMain.handle(
    "compare_start",
    async (_event, request: CompareStartRequest) => {
      const invalid = validateCompareName(request.name)
      if (invalid) throw new Error(invalid)
      trackEvent("compare_start", {
        agents: request.agents.length,
        tries: request.tries,
      })
      await cli.startDetached(compareRunArgs(request), logPath(request.name))
      await untilSaved(request.name)
    },
  )

  ipcMain.handle(
    "compare_resume",
    async (_event, args: { name: string; retryFailed?: boolean }) => {
      await cli.startDetached(
        [
          "compare",
          "run",
          args.name,
          ...(args.retryFailed ? ["--retry-failed"] : []),
        ],
        logPath(args.name),
      )
    },
  )

  ipcMain.handle(
    "compare_keep",
    async (_event, args: { name: string; candidate: string }) => {
      trackEvent("compare_keep", {})
      await cli.runRaw(["compare", "keep", args.name, args.candidate])
    },
  )

  ipcMain.handle(
    "compare_answer",
    async (_event, args: { name: string; candidate: string; text: string }) => {
      await cli.startDetached(
        ["compare", "answer", args.name, args.candidate, args.text],
        logPath(args.name),
      )
    },
  )

  ipcMain.handle("compare_cancel", async (_event, args: { name: string }) => {
    await cli.runRaw(["compare", "cancel", args.name])
  })

  ipcMain.handle(
    "compare_delete",
    async (_event, args: { name: string; force?: boolean }) => {
      await cli.runRaw([
        "compare",
        "delete",
        args.name,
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
