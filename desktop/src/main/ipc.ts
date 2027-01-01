import { join } from "node:path"
import { pathToFileURL } from "node:url"
import { app, dialog, ipcMain } from "electron"
import { registerGatewayIpc } from "./gateway-ipc.js"
import { registerAddressIpc } from "./ipc/addresses.js"
import { registerAppIpc } from "./ipc/app.js"
import { registerCompareIpc } from "./ipc/compare.js"
import type { IpcDependencies } from "./ipc/dependencies.js"
import { registerEvidenceIpc } from "./ipc/evidence.js"
import { registerExpiryIpc } from "./ipc/expiry.js"
import { registerForkIpc } from "./ipc/fork.js"
import { registerMachineIpc } from "./ipc/machines.js"
import { registerPoolIpc } from "./ipc/pools.js"
import { registerProviderIpc } from "./ipc/providers.js"
import { registerSecretIpc } from "./ipc/secrets.js"
import { registerTerminalIpc } from "./ipc/terminal.js"
import { registerWorkspaceIpc } from "./ipc/workspaces.js"
import { registerWslIpc } from "./ipc/wsl.js"
import { mainLog, registeredSecretValues } from "./logging.js"
import { ProviderIconReader } from "./provider-icons.js"
import { createRendererErrorHandler } from "./renderer-error.js"

export function registerIpcHandlers(deps: IpcDependencies): {
  tunnelProcesses: Map<string, import("node:child_process").ChildProcess>
  scheduleProviderUpdateCheck: () => void
  scheduleExpirySweep: () => void
  runInitialProviderUpdateCheck: () => void
  workspaceActions: {
    stop: (workspaceId: string) => Promise<void>
    start: (workspaceId: string) => Promise<void>
  }
} {
  const { getMainWindow } = deps
  const secretDocumentURL =
    !app.isPackaged && process.env.ELECTRON_RENDERER_URL
      ? process.env.ELECTRON_RENDERER_URL
      : pathToFileURL(join(__dirname, "../renderer/index.html")).href
  ipcMain.on(
    "renderer-error",
    createRendererErrorHandler({
      getWindow: getMainWindow,
      expectedDocumentURL: secretDocumentURL,
      log: (summary) => mainLog.error("Renderer error", summary),
      registeredValues: registeredSecretValues,
    }),
  )
  if (deps.gateway)
    registerGatewayIpc({
      ipcMain,
      getMainWindow,
      secretDocumentURL,
      service: deps.gateway,
      showOpenDialog: (win, options) => dialog.showOpenDialog(win, options),
    })
  const { secretSession } = registerSecretIpc(deps, secretDocumentURL)
  const workspaces = registerWorkspaceIpc(deps, secretDocumentURL)
  const providerIcons = new ProviderIconReader(deps.cli)
  const updates = registerProviderIpc(deps, secretDocumentURL, providerIcons)
  registerMachineIpc(deps, secretDocumentURL, providerIcons)
  registerTerminalIpc(deps)
  registerAppIpc(deps, secretSession)
  registerCompareIpc(deps)
  registerForkIpc(deps, secretDocumentURL)
  registerEvidenceIpc(deps)
  registerPoolIpc(deps)
  registerWslIpc(deps)
  registerAddressIpc(deps)
  const expiry = registerExpiryIpc(deps, workspaces.tunnelProcesses)

  return { ...workspaces, ...updates, ...expiry }
}
