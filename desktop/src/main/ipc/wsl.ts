import { ipcMain } from "electron"
import type { WslSnapshot } from "../../shared/wsl.js"
import { listWslWorkspaces } from "../wsl.js"
import type { IpcDependencies } from "./dependencies.js"

export function registerWslIpc(deps: IpcDependencies): void {
  const inFlight = new Map<string, Promise<WslSnapshot>>()

  ipcMain.handle("wsl_supported", () => process.platform === "win32")

  ipcMain.handle("wsl_workspaces_list", (): Promise<WslSnapshot> => {
    const settings = deps.settingsService?.get()
    if (process.platform !== "win32" || !settings?.showWslWorkspaces)
      return Promise.resolve({ state: "off" })
    const target = {
      distribution: settings.wslDistribution,
      devsyPath: settings.wslDevsyPath,
    }
    const key = JSON.stringify(target)
    let pending = inFlight.get(key)
    if (!pending) {
      pending = listWslWorkspaces(target).finally(() => inFlight.delete(key))
      inFlight.set(key, pending)
    }
    return pending
  })
}
