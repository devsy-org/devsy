import { ipcMain } from "electron"
import type { ProviderIconReader } from "../provider-icons.js"
import { isTrustedSecretIpcSender } from "../secret-ipc-policy.js"
import type { IpcDependencies } from "./dependencies.js"
import { secretRequestDenied } from "./errors.js"

export function registerMachineIpc(
  deps: IpcDependencies,
  secretDocumentURL: string,
  providerIcons: ProviderIconReader,
) {
  const { cli, state, machineDiagnosticsManager, getMainWindow } = deps

  // ── Machines ──
  ipcMain.handle("machine_list", () => state.machineList())

  ipcMain.handle(
    "machine_create",
    async (
      _event,
      args: {
        name: string
        provider: string
        options?: Record<string, string>
      },
    ) => {
      const cliArgs = [
        "machine",
        "create",
        args.name,
        "--provider",
        args.provider,
      ]
      for (const [k, v] of Object.entries(args.options ?? {})) {
        cliArgs.push("--option", `${k}=${v}`)
      }
      await cli.runRaw(cliArgs)
    },
  )

  ipcMain.handle(
    "machine_delete",
    async (_event, args: { id: string; force?: boolean }) => {
      const key = { context: state.currentContext(), machineId: args.id }
      const cliArgs = ["machine", "delete", args.id, "--context", key.context]
      if (args.force) cliArgs.push("--force")
      await cli.runRaw(cliArgs)
      machineDiagnosticsManager?.delete(key)
    },
  )

  ipcMain.handle("machine_start", async (_event, args: { id: string }) => {
    await cli.runRaw(["machine", "start", args.id])
  })

  ipcMain.handle("machine_stop", async (_event, args: { id: string }) => {
    const key = { context: state.currentContext(), machineId: args.id }
    await cli.runRaw(["machine", "stop", args.id, "--context", key.context])
    machineDiagnosticsManager?.markStopped(key)
  })

  ipcMain.handle("machine_status", async (_event, args: { id: string }) => {
    return cli.runRaw(["machine", "status", args.id, "--result-format", "json"])
  })

  ipcMain.handle("machine_diagnostics_get", (_event, args: { id: string }) => {
    return (
      machineDiagnosticsManager?.getCached({
        context: state.currentContext(),
        machineId: args.id,
      }) ?? null
    )
  })

  ipcMain.handle(
    "machine_diagnostics_refresh",
    async (_event, args: { id: string }) => {
      if (!machineDiagnosticsManager)
        throw new Error("machine diagnostics manager is unavailable")
      const key = { context: state.currentContext(), machineId: args.id }
      const merged = await machineDiagnosticsManager.refresh(key)
      getMainWindow()?.webContents.send("machine-diagnostics-changed", {
        machineId: args.id,
        context: key.context,
        diagnostics: merged,
      })
      return merged
    },
  )

  // ── Contexts ──
  ipcMain.handle("context_list", () => state.contextList())

  ipcMain.handle("context_use", async (_event, args: { name: string }) => {
    await cli.runRaw(["context", "use", args.name])
    providerIcons.invalidateAll()
  })

  ipcMain.handle(
    "context_options",
    async (_event, args: { context?: string }) => {
      const cliArgs = ["context", "get"]
      if (args.context) cliArgs.push("--context", args.context)
      return cli.run(cliArgs)
    },
  )

  ipcMain.handle(
    "context_set_options",
    async (_event, args: { options: string[]; context?: string }) => {
      const cliArgs: string[] = ["context", "set"]
      if (args.context) cliArgs.push(args.context)
      for (const opt of args.options) {
        cliArgs.push("-o", opt)
      }
      await cli.runRaw(cliArgs)
    },
  )

  ipcMain.handle("context_create", async (_event, args: { name: string }) => {
    // The Go CLI's `context create` auto-activates the new context.
    // Restore the previous active context so creating doesn't switch away.
    const { activeContext: prev } = state.contextList()
    await cli.runRaw(["context", "create", args.name])
    if (prev) {
      await cli.runRaw(["context", "use", prev])
    }
  })

  ipcMain.handle("context_delete", async (event, args: { name: string }) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    await cli.runRaw(["context", "delete", args.name])
    providerIcons.invalidateAll()
  })
}
