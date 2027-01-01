import { ipcMain } from "electron"
import type { IpcDependencies } from "./dependencies.js"

export function registerAddressIpc(deps: IpcDependencies): void {
  ipcMain.handle("addresses_https_status", async (): Promise<boolean> => {
    const status = await deps.cli.run<{ trusted: boolean }>([
      "certificate",
      "status",
    ])
    return status.trusted
  })

  ipcMain.handle(
    "addresses_https_set",
    async (_event, args: { enabled: boolean }): Promise<void> => {
      if (typeof args?.enabled !== "boolean")
        throw new Error("enabled must be true or false")
      const action = args.enabled ? "trust" : "untrust"
      await deps.cli.runRaw(["certificate", action])
    },
  )
}
