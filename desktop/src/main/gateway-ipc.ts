import type {
  BrowserWindow,
  IpcMain,
  OpenDialogOptions,
  OpenDialogReturnValue,
} from "electron"
import {
  GATEWAY_CHANNELS,
  type GatewayKeyPick,
  type GatewayReply,
} from "../shared/gateway.js"
import { type GatewayService, gatewayFailure } from "./gateway.js"
import { isTrustedSecretIpcSender } from "./secret-ipc-policy.js"

export interface GatewayIpcDeps {
  ipcMain: Pick<IpcMain, "handle">
  getMainWindow: () => BrowserWindow | null
  secretDocumentURL: string
  service: GatewayService
  showOpenDialog: (
    win: BrowserWindow,
    options: OpenDialogOptions,
  ) => Promise<OpenDialogReturnValue>
}

type ChannelName = keyof typeof GATEWAY_CHANNELS

const GRANT_SPECIFIC: ReadonlySet<ChannelName> = new Set([
  "grant",
  "revoke",
  "config",
])

/**
 * Registers every gateway channel. Reads are restricted like mutations: the
 * data names workspaces, keys and remote addresses. Handlers never throw.
 */
export function registerGatewayIpc(deps: GatewayIpcDeps): void {
  const { service } = deps

  const pickPublicKey = async (): Promise<
    GatewayReply<GatewayKeyPick | null>
  > => {
    const win = deps.getMainWindow()
    if (!win)
      return gatewayFailure("untrusted-sender", "No application window.")
    const result = await deps.showOpenDialog(win, {
      title: "Choose a public key",
      properties: ["openFile"],
      filters: [
        { name: "Public key", extensions: ["pub"] },
        { name: "All files", extensions: ["*"] },
      ],
    })
    const path = result.filePaths[0]
    if (result.canceled || !path) return { ok: true, value: null }
    return { ok: true, value: service.registerPick(path) }
  }

  const routes: Record<
    ChannelName,
    (args: unknown) => Promise<GatewayReply<unknown>>
  > = {
    status: () => service.status(),
    list: () => service.list(),
    configure: (args) => service.configure(args),
    start: () => service.start(),
    stop: () => service.stop(),
    grant: (args) => service.grant(args),
    setWorkspaceAccess: (args) => service.setWorkspaceAccess(args),
    revoke: (args) => service.revoke(args),
    config: (args) => service.config(args),
    sessions: () => service.sessions(),
    disconnect: (args) => service.disconnect(args),
    pickPublicKey,
  }

  for (const name of Object.keys(routes) as ChannelName[]) {
    deps.ipcMain.handle(
      GATEWAY_CHANNELS[name],
      async (event, args?: unknown): Promise<GatewayReply<unknown>> => {
        if (
          !isTrustedSecretIpcSender(
            event,
            deps.getMainWindow(),
            deps.secretDocumentURL,
          )
        )
          return gatewayFailure(
            "untrusted-sender",
            "Remote access requires the main application window.",
          )
        try {
          return await routes[name](args)
        } catch {
          return gatewayFailure(
            "cli-failed",
            "The gateway request failed unexpectedly.",
            GRANT_SPECIFIC.has(name),
          )
        }
      },
    )
  }
}
