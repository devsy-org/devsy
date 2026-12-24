import { ipcMain } from "electron"
import type { ExpiryChoice } from "../../shared/expiry.js"
import { ExpiryGuard } from "../expiry-guard.js"
import { mainLog } from "../logging.js"
import type { IpcDependencies } from "./dependencies.js"

export function registerExpiryIpc(
  deps: IpcDependencies,
  tunnelProcesses: ReadonlyMap<string, unknown>,
) {
  const { cli, state, workspaceJobs, getMainWindow } = deps

  const expiryGuard = new ExpiryGuard({
    workspaces: () => state.workspaceList(),
    prune: async (workspaceId, stopOnly) => {
      await cli.runRaw([
        "workspace",
        "prune",
        "--expired",
        ...(stopOnly ? ["--stop-only"] : []),
        workspaceId,
      ])
      await deps.refreshWorkspaces?.()
    },
    extend: async (workspaceId, onExpiry) => {
      await cli.runRaw([
        "workspace",
        "expire",
        workspaceId,
        "--expires-after",
        "24h",
        "--on-expiry",
        onExpiry,
      ])
      await deps.refreshWorkspaces?.()
    },
    hasOpenSession: (workspaceId) =>
      deps.pty.hasWorkspaceSessions(workspaceId) ||
      tunnelProcesses.has(workspaceId) ||
      workspaceJobs.isRunning(workspaceId),
    closeSessions: (workspaceId) => deps.pty.cancelFor(workspaceId),
    announce: (prompt) => deps.announceExpiry?.(prompt) ?? false,
    changed: (prompts) =>
      getMainWindow()?.webContents.send("expiry-prompts-changed", prompts),
    onError: (error) =>
      mainLog.warn(`Expired workspace cleanup failed: ${String(error)}`),
  })

  ipcMain.handle("expiry_prompts", () => expiryGuard.prompts())
  ipcMain.handle(
    "expiry_resolve",
    async (_event, args: { workspaceId: string; choice: ExpiryChoice }) => {
      await expiryGuard.resolve(args.workspaceId, args.choice)
    },
  )

  return {
    scheduleExpirySweep(): void {
      setInterval(() => void expiryGuard.tick(), 60 * 1000)
    },
  }
}
