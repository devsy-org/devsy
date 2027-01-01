import { ipcMain } from "electron"
import type { IpcDependencies } from "./dependencies.js"

export function registerAddressIpc(deps: IpcDependencies): void {
  ipcMain.handle("addresses_https_status", async (): Promise<boolean> => {
    const status = await deps.cli.run<{ trusted: boolean }>([
      "workspace",
      "addresses",
      "trust",
      "--check",
    ])
    return status.trusted
  })

  ipcMain.handle(
    "addresses_https_set",
    async (_event, args: { enabled: boolean }): Promise<void> => {
      const action = args.enabled === true ? "trust" : "untrust"
      await deps.cli.runRaw(["workspace", "addresses", action])
    },
  )
}
