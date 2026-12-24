import type { BrowserWindow } from "electron"
import { dialog, ipcMain } from "electron"
import type { CLIError } from "../../shared/cli-error.js"
import { trackEvent } from "../analytics.js"
import type { CliInvocationOptions } from "../cli.js"
import { isTrustedSecretIpcSender } from "../secret-ipc-policy.js"
import { SecretSession } from "../secret-session.js"
import type { IpcDependencies } from "./dependencies.js"
import { secretRequestDenied } from "./errors.js"

interface SecretIpcFailure {
  ok: false
  message: string
}

type SecretUnlockResult = (SecretIpcFailure | { ok: true }) & {
  remembered?: true
}

type SecretUnlockInput =
  | SecretIpcFailure
  | { ok: true; requestId?: string; passphrase?: string; remember: boolean }

const protectionDescriptions: Record<string, string> = {
  "set-passphrase": "Set a passphrase for all file-backed secrets?",
  "change-passphrase": "Change the passphrase for all file-backed secrets?",
  "remove-passphrase":
    "Remove passphrase protection from all file-backed secrets?",
  remember: "Remember the secrets passphrase in your OS keychain?",
  forget: "Forget the secrets passphrase stored in your OS keychain?",
}

function protectionFailure(
  err: unknown,
  credentials: Array<string | undefined>,
): { ok: false; message: string; cliError?: CLIError } {
  const redact = (value: string) =>
    credentials.reduce<string>(
      (text, credential) =>
        credential ? text.replaceAll(credential, "***") : text,
      value,
    )
  const error = (err as { cliError?: CLIError } | null)?.cliError
  const cliError = error
    ? {
        code: redact(error.code),
        message: redact(error.message),
        hint: error.hint ? redact(error.hint) : undefined,
        context: error.context
          ? Object.fromEntries(
              Object.entries(error.context).map(([key, value]) => [
                redact(key),
                redact(value),
              ]),
            )
          : undefined,
      }
    : undefined
  return {
    ok: false,
    message: cliError?.message ?? "Secret protection operation failed.",
    cliError,
  }
}

/** Validate and snapshot renderer input before any asynchronous approval. */
function validateSecretUnlockInput(args: unknown): SecretUnlockInput {
  if (!args || typeof args !== "object")
    return { ok: false, message: "Invalid unlock request." }
  const input = args as {
    requestId?: string
    passphrase?: unknown
    remember?: unknown
  }
  const passphrase = input.passphrase
  const remember = input.remember === undefined ? false : input.remember
  if (typeof remember !== "boolean")
    return { ok: false, message: "Invalid remember preference." }
  if (
    passphrase !== undefined &&
    (typeof passphrase !== "string" || !passphrase.trim())
  )
    return { ok: false, message: "Enter a non-empty passphrase." }
  return { ok: true, requestId: input.requestId, passphrase, remember }
}

interface SecretEntry {
  name: string
  context: string
  created?: string
  lastUsed?: string
  orphaned?: boolean
  availability?:
    | "available"
    | "locked"
    | "missing"
    | "backend_unavailable"
    | "unknown"
  backend?: "keyring" | "file"
  attached?: boolean
}

interface EnvEntry {
  name: string
  value: string
  context: string
  attached: boolean
}

export function registerSecretIpc(
  deps: IpcDependencies,
  secretDocumentURL: string,
) {
  const { cli, getMainWindow } = deps
  const secretSession = new SecretSession(deps.secretSessionTimeoutMs)

  // Clearing the session revokes cache updates from protection operations already in flight.
  let secretCacheGeneration = 0
  const requestSecretUnlock = async () => {
    const win = getMainWindow()
    return secretSession.request(
      (requestId) => {
        if (!win || win.isDestroyed()) return false
        if (win.isMinimized()) win.restore()
        if (!win.isVisible()) win.show()
        win.focus()
        win.webContents.send("secret_unlock_required", { requestId })
        return true
      },
      win
        ? (cancel) => {
            const onNavigation = (
              _event: Electron.Event,
              _url: string,
              isInPlace: boolean,
              isMainFrame: boolean,
            ) => {
              if (!isInPlace && isMainFrame) cancel()
            }
            const onRendererGone = () => cancel()
            const onClosed = () => cancel()
            win.webContents.on("did-start-navigation", onNavigation)
            win.webContents.on("render-process-gone", onRendererGone)
            win.webContents.on("destroyed", onRendererGone)
            win.on("closed", onClosed)
            return () => {
              win.webContents.removeListener(
                "did-start-navigation",
                onNavigation,
              )
              win.webContents.removeListener(
                "render-process-gone",
                onRendererGone,
              )
              win.webContents.removeListener("destroyed", onRendererGone)
              win.removeListener("closed", onClosed)
            }
          }
        : undefined,
    )
  }
  cli.setUnlockHandler(requestSecretUnlock)
  const staleSecretUnlockRequest: SecretIpcFailure = {
    ok: false,
    message: "Unlock request is no longer active.",
  }

  const rememberedUnlockCanceled = {
    ok: false,
    remembered: true,
    message:
      "The passphrase was saved in the OS keychain, but unlocking was canceled. Use Forget to remove the remembered credential.",
  } satisfies SecretUnlockResult
  const credentialSubmissions = new Set<string>()
  const secretUnlockNotices = new Map<
    string,
    { requestId: string; message: string }
  >()

  function retainRememberedUnlockNotice(requestId: string): SecretUnlockResult {
    if (!secretUnlockNotices.has(requestId)) {
      secretUnlockNotices.set(requestId, {
        requestId,
        message: rememberedUnlockCanceled.message,
      })
      try {
        const win = getMainWindow()
        if (win && !win.isDestroyed() && !win.webContents.isDestroyed())
          win.webContents.send("secret_unlock_notice")
      } catch {
        // The replacement renderer can fetch retained notices after mounting.
      }
    }
    return rememberedUnlockCanceled
  }

  ipcMain.handle("secret_unlock_notices", (event) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    return { ok: true, notices: [...secretUnlockNotices.values()] }
  })
  ipcMain.handle("secret_unlock_notice_ack", (event, args: unknown) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    const requestId =
      args &&
      typeof args === "object" &&
      !Array.isArray(args) &&
      "requestId" in args
        ? args.requestId
        : undefined
    if (typeof requestId !== "string" || !requestId.trim())
      return { ok: false, message: "A valid unlock request ID is required." }
    secretUnlockNotices.delete(requestId)
    return { ok: true }
  })

  function pendingSecretUnlockFailure(
    event: Electron.IpcMainInvokeEvent,
    requestId: string | undefined,
  ): SecretIpcFailure | undefined {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    if (!secretSession.isPending(requestId)) return staleSecretUnlockRequest
    return undefined
  }

  async function rememberUnlockCredential(
    event: Electron.IpcMainInvokeEvent,
    win: BrowserWindow,
    requestId: string | undefined,
    passphrase: string,
  ): Promise<SecretUnlockResult> {
    try {
      const confirmation = await dialog.showMessageBox(win, {
        type: "warning",
        title: "Secret protection",
        message: "Remember the secrets passphrase in your OS keychain?",
        detail:
          "This changes the shared secret store across all contexts. Approved saving may finish after unlock cancellation; Forget removes the saved credential.",
        buttons: ["Cancel", "Continue"],
        defaultId: 0,
        cancelId: 0,
        noLink: true,
      })
      const approvalFailure = pendingSecretUnlockFailure(event, requestId)
      if (approvalFailure) return approvalFailure
      if (confirmation.response !== 1)
        return { ok: false, message: "Secret protection change canceled." }
      await cli.runRaw(["secret", "protection", "remember"], {
        env: { DEVSY_SECRETS_PASSPHRASE: passphrase },
        unlockRetried: true,
      })
      if (pendingSecretUnlockFailure(event, requestId))
        return rememberedUnlockCanceled
      return { ok: true, remembered: true }
    } catch {
      return {
        ok: false,
        message: "The passphrase could not be verified and remembered.",
      }
    }
  }

  function completeSecretUnlock(
    event: Electron.IpcMainInvokeEvent,
    requestId: string | undefined,
    passphrase: string | undefined,
  ): SecretIpcFailure | { ok: true } {
    const failure = pendingSecretUnlockFailure(event, requestId)
    if (failure) return failure
    if (!secretSession.submit(requestId, passphrase))
      return staleSecretUnlockRequest
    return { ok: true }
  }

  async function applySecretUnlockCredential(
    event: Electron.IpcMainInvokeEvent,
    win: BrowserWindow,
    requestId: string,
    passphrase: string,
    remember: boolean,
  ): Promise<SecretUnlockResult> {
    if (!remember) return completeSecretUnlock(event, requestId, passphrase)
    const remembered = await rememberUnlockCredential(
      event,
      win,
      requestId,
      passphrase,
    )
    if (!remembered.ok)
      return remembered.remembered
        ? retainRememberedUnlockNotice(requestId)
        : remembered
    // Approval authorizes persistence, but stale completion must not settle a newer unlock.
    const completed = completeSecretUnlock(event, requestId, passphrase)
    if (!completed.ok) return retainRememberedUnlockNotice(requestId)
    return { ok: true, remembered: true }
  }

  ipcMain.handle("secret_unlock_submit", async (event, args: unknown) => {
    const win = getMainWindow()
    if (!win || !isTrustedSecretIpcSender(event, win, secretDocumentURL))
      return secretRequestDenied
    const input = validateSecretUnlockInput(args)
    if (!input.ok) return input
    const { requestId, passphrase, remember } = input
    if (!secretSession.isPending(requestId)) return staleSecretUnlockRequest
    // Cancellation remains available while this request's approved remember is running.
    if (passphrase === undefined)
      return completeSecretUnlock(event, requestId, undefined)
    if (credentialSubmissions.has(requestId))
      return {
        ok: false,
        message: "An unlock submission is already in progress.",
      }
    credentialSubmissions.add(requestId)
    try {
      return await applySecretUnlockCredential(
        event,
        win,
        requestId,
        passphrase,
        remember,
      )
    } finally {
      credentialSubmissions.delete(requestId)
    }
  })
  ipcMain.handle("secret_unlock_request", async (event) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    const generation = secretCacheGeneration
    const passphrase = await requestSecretUnlock()
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    if (passphrase === undefined || generation !== secretCacheGeneration)
      return { ok: false, message: "Secret unlock canceled." }
    try {
      const status = await cli.run<{
        availability: string
        reasonCode?: string
      }>(["secret", "protection", "status"], {
        env: { DEVSY_SECRETS_PASSPHRASE: passphrase },
        allowUnlockPrompt: false,
      })
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      if (generation !== secretCacheGeneration)
        return { ok: false, message: "Secret unlock canceled." }
      if (status.availability !== "available") {
        const message = "The secret store could not be unlocked."
        return {
          ok: false,
          message,
          cliError: {
            code: (status.reasonCode ?? "unlock_failed").replaceAll(
              passphrase,
              "***",
            ),
            message,
          },
        }
      }
      updateProtectedSessionCredential(event, generation, passphrase)
      return { ok: true }
    } catch (err) {
      const error = (err as { cliError?: CLIError } | null)?.cliError
      const message = "The secret store could not be unlocked."
      return {
        ok: false,
        message,
        cliError: error
          ? {
              code: error.code.replaceAll(passphrase, "***"),
              message,
            }
          : undefined,
      }
    }
  })
  ipcMain.handle("secret_protection_status", async (event) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    return {
      ...(await cli.run<Record<string, unknown>>([
        "secret",
        "protection",
        "status",
      ])),
      sessionUnlocked: cli.hasSessionPassphrase(),
    }
  })
  ipcMain.handle("secret_session_clear", async (event) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    secretCacheGeneration++
    cli.setSessionPassphrase(undefined)
    secretSession.cancelCurrent()
  })
  function protectionApprovalFailure(
    event: Electron.IpcMainInvokeEvent,
    generation: number,
    response: number,
  ): SecretIpcFailure | undefined {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    if (generation !== secretCacheGeneration || response !== 1)
      return { ok: false, message: "Secret protection change canceled." }
    return undefined
  }

  function updateProtectedSessionCredential(
    event: Electron.IpcMainInvokeEvent,
    generation: number,
    value: string | undefined,
  ): void {
    if (generation !== secretCacheGeneration) return
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return
    cli.setSessionPassphrase(value)
  }

  ipcMain.handle(
    "secret_protection_action",
    async (
      event,
      args: {
        action: string
        newPassphrase?: string
        currentPassphrase?: string
      },
    ) => {
      const win = getMainWindow()
      if (!win || !isTrustedSecretIpcSender(event, win, secretDocumentURL))
        return secretRequestDenied
      const allowed = [
        "set-passphrase",
        "change-passphrase",
        "remove-passphrase",
        "remember",
        "forget",
      ]
      if (!args || typeof args !== "object" || !allowed.includes(args.action))
        return { ok: false, message: "Unknown protection action." }
      const action = args.action
      const { newPassphrase, currentPassphrase } = args
      if (
        currentPassphrase !== undefined &&
        typeof currentPassphrase !== "string"
      )
        return { ok: false, message: "Enter a valid current passphrase." }
      if (newPassphrase !== undefined && typeof newPassphrase !== "string")
        return { ok: false, message: "Enter a non-empty passphrase." }
      const options: CliInvocationOptions = {
        allowUnlockPrompt: false,
        ...(currentPassphrase !== undefined
          ? { env: { DEVSY_SECRETS_PASSPHRASE: currentPassphrase } }
          : {}),
      }
      const cacheGeneration = secretCacheGeneration
      const changesPassphrase = [
        "set-passphrase",
        "change-passphrase",
      ].includes(action)
      try {
        const command = ["secret", "protection", action]
        if (changesPassphrase) {
          if (typeof newPassphrase !== "string" || !newPassphrase.trim())
            return { ok: false, message: "Enter a non-empty passphrase." }
        }
        const confirmation = await dialog.showMessageBox(win, {
          type: "warning",
          title: "Secret protection",
          message: protectionDescriptions[action],
          detail: "This changes the shared secret store across all contexts.",
          buttons: ["Cancel", "Continue"],
          defaultId: 0,
          cancelId: 0,
          noLink: true,
        })
        const approvalFailure = protectionApprovalFailure(
          event,
          cacheGeneration,
          confirmation.response,
        )
        if (approvalFailure) return approvalFailure
        if (changesPassphrase && typeof newPassphrase === "string") {
          await cli.runRawStdin([...command, "--stdin"], newPassphrase, options)
          updateProtectedSessionCredential(
            event,
            cacheGeneration,
            newPassphrase,
          )
        } else {
          await cli.runRaw(command, options)
          if (action === "remove-passphrase")
            updateProtectedSessionCredential(event, cacheGeneration, undefined)
        }
        return { ok: true }
      } catch (err) {
        return protectionFailure(err, [currentPassphrase, newPassphrase])
      }
    },
  )

  function variableContextArgs(context: string | undefined): string[] {
    if (context === undefined) return []
    if (typeof context !== "string" || !context.trim())
      throw new Error("A valid context is required.")
    return ["--context", context]
  }

  ipcMain.handle("secret_list", async (event) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    return cli.run<SecretEntry[]>(["secret", "list"])
  })

  // Returns an envelope rather than throwing so a structured cliError survives
  // the IPC boundary (see provider_init above).
  ipcMain.handle(
    "secret_set",
    async (event, args: { name: string; value: string; context?: string }) => {
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      trackEvent("secret_set")
      try {
        await cli.runRawStdin(
          [
            ...variableContextArgs(args.context),
            "secret",
            "set",
            args.name,
            "--stdin",
          ],
          args.value,
        )
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "secret_delete",
    async (event, args: { name: string; context?: string }) => {
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      trackEvent("secret_delete")
      try {
        await cli.runRaw([
          ...variableContextArgs(args.context),
          "secret",
          "delete",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "secret_attach",
    async (event, args: { name: string; context: string }) => {
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      trackEvent("secret_attach")
      try {
        if (!args.context) throw new Error("context is required")
        await cli.runRaw([
          "--context",
          args.context,
          "secret",
          "attach",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "secret_detach",
    async (event, args: { name: string; context: string }) => {
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      trackEvent("secret_detach")
      try {
        if (!args.context) throw new Error("context is required")
        await cli.runRaw([
          "--context",
          args.context,
          "secret",
          "detach",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle("env_list", async (_event, args?: { context?: string }) =>
    cli.run<EnvEntry[]>([...variableContextArgs(args?.context), "env", "list"]),
  )

  // Returns an envelope rather than throwing so a structured cliError survives
  // the IPC boundary (see provider_init above).
  ipcMain.handle(
    "env_set",
    async (_event, args: { name: string; value: string; context?: string }) => {
      trackEvent("env_set")
      try {
        await cli.runRaw([
          ...variableContextArgs(args.context),
          "env",
          "set",
          args.name,
          "--value",
          args.value,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "env_delete",
    async (_event, args: { name: string; context: string }) => {
      trackEvent("env_delete")
      try {
        if (!args.context) throw new Error("context is required")
        await cli.runRaw([
          "--context",
          args.context,
          "env",
          "delete",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "env_attach",
    async (_event, args: { name: string; context: string }) => {
      trackEvent("env_attach")
      try {
        if (!args.context) throw new Error("context is required")
        await cli.runRaw([
          "--context",
          args.context,
          "env",
          "attach",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  ipcMain.handle(
    "env_detach",
    async (_event, args: { name: string; context: string }) => {
      trackEvent("env_detach")
      try {
        if (!args.context) throw new Error("context is required")
        await cli.runRaw([
          "--context",
          args.context,
          "env",
          "detach",
          args.name,
        ])
        return { ok: true } as const
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const message = err instanceof Error ? err.message : String(err)
        return { ok: false, message, cliError } as const
      }
    },
  )

  return { secretSession }
}
