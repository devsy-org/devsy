import { ipcMain } from "electron"
import type { CLIError } from "../../shared/cli-error.js"
import {
  normalizeOperationStatus,
  parseCliEnvelope,
} from "../../shared/cli-error.js"
import type { ProviderIconRequest } from "../../shared/provider-icon.js"
import { trackEvent } from "../analytics.js"
import type { ProviderIconReader } from "../provider-icons.js"
import type { ProviderActivity } from "../provider-jobs.js"
import {
  checkProviderUpdates,
  listProviderVersions,
  type UpdateInfo,
} from "../provider-versions.js"
import { isTrustedSecretIpcSender } from "../secret-ipc-policy.js"
import { type ProviderEntry, parseProviderEntries } from "../watcher.js"
import type { IpcDependencies } from "./dependencies.js"
import { errorMessage } from "./errors.js"
import {
  displayCliLine,
  formatLogLine,
  redactCLIError,
  redactOperationStatus,
  redactSensitiveText,
} from "./progress.js"

function providerVersionFlags(tag: unknown, required = false): string[] {
  if (tag === undefined || tag === "") {
    if (!required) return []
    throw new Error("A provider version tag is required.")
  }
  if (typeof tag !== "string")
    throw new Error("Provider version tag must be a string.")
  return ["--version", tag]
}

// Cache for provider update checks. Seeded on launch and refreshed every 6 hours.
let providerUpdateCache: Record<string, UpdateInfo> = {}
let providerUpdateCacheCheckedAt: string | null = null

export function registerProviderIpc(
  deps: IpcDependencies,
  secretDocumentURL: string,
  providerIcons: ProviderIconReader,
) {
  const { cli, state, providerJobs, getMainWindow } = deps
  let providerIconContextRevision = -1
  const providerIconIdentityRevisions = new Map<string, number>()

  /**
   * Track a provider job for the duration of fn, so the job cannot outlive the
   * work it describes. Opening a job in one place and closing it in another
   * leaves the card spinning forever on any path that forgets.
   *
   * Errors are recorded on the job and rethrown, leaving the caller's own
   * error handling intact.
   */
  async function withProviderJob<T>(
    name: string,
    activity: ProviderActivity,
    fn: () => Promise<T>,
  ): Promise<T> {
    providerJobs.start(name, activity)
    let result: T
    try {
      result = await fn()
    } catch (error) {
      providerIcons.invalidateProvider(name)
      const cliError = (error as { cliError?: CLIError }).cliError
        ? redactCLIError((error as { cliError: CLIError }).cliError)
        : undefined
      await providerJobs.finish(
        name,
        cliError ??
          redactCLIError({
            code: "provider_failed",
            message: errorMessage(error),
          }),
      )
      throw error
    }
    providerIcons.invalidateProvider(name)
    await providerJobs.finish(name)
    return result
  }

  /**
   * Run a provider CLI command, feeding its NDJSON status lines into the job
   * registry so the UI tracks phases as they happen instead of only learning
   * the outcome at exit.
   */
  function runProviderWithStatus(
    name: string,
    cliArgs: string[],
  ): Promise<void> {
    return new Promise((resolve, reject) => {
      cli
        .runStreaming(
          cliArgs,
          (line, stream) => {
            if (stream !== "stdout") return
            const envelope = parseCliEnvelope(line)
            if (envelope?.kind === "status") {
              const status = redactOperationStatus(
                normalizeOperationStatus(envelope),
              )
              providerJobs.reportStatus(name, status)
            }
          },
          (code, cliError) => {
            if (code === 0) {
              resolve()
              return
            }
            const message =
              cliError?.message ?? `${cliArgs.join(" ")} exited with ${code}`
            reject(Object.assign(new Error(message), { cliError }))
          },
        )
        .catch(reject)
    })
  }

  // ── Providers ──
  ipcMain.handle("provider_list", async () => {
    const readRevision = state.providerReadRevision()
    const raw = await cli.run<Record<string, ProviderEntry>>([
      "provider",
      "list",
    ])
    const providers = parseProviderEntries(raw)
    state.updateProviders(providers, readRevision)
    return state.providerList()
  })

  // Installed-asset reader only: the renderer names a provider and theme, never
  // a URL or path. Same top-level-document sender policy as secret IPC.
  ipcMain.handle("provider_icon", async (event, args: ProviderIconRequest) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      throw new Error("Provider icons require the main application window.")
    const context = args?.context || state.currentContext()
    const contextRevision = state.providerIconContextReadRevision()
    if (contextRevision !== providerIconContextRevision) {
      providerIcons.invalidateAll()
      providerIconContextRevision = contextRevision
    }
    const providerName = args.providerName
    const identityKey = `${context}\0${providerName}`
    const identityRevision = state.providerIconIdentityReadRevision(
      context,
      providerName,
    )
    const previousIdentityRevision =
      providerIconIdentityRevisions.get(identityKey)
    if (
      previousIdentityRevision !== undefined &&
      previousIdentityRevision !== identityRevision
    )
      providerIcons.invalidateProvider(providerName)
    providerIconIdentityRevisions.set(identityKey, identityRevision)

    const result = await providerIcons.read({ ...args, context })
    const currentContextRevision = state.providerIconContextReadRevision()
    if (currentContextRevision !== contextRevision) {
      providerIcons.invalidateAll()
      providerIconContextRevision = currentContextRevision
      return { revision: "", stale: true }
    }

    const currentIdentityRevision = state.providerIconIdentityReadRevision(
      context,
      providerName,
    )
    if (currentIdentityRevision !== identityRevision) {
      providerIcons.invalidateProvider(providerName)
      const current =
        context === state.currentContext()
          ? state
              .providerList()
              .find((provider) => provider.name === providerName)
          : undefined
      return { revision: current?.iconRevision ?? "", stale: true }
    }
    return result
  })

  ipcMain.handle(
    "provider_add",
    async (
      _event,
      args: { name: string; source?: string; singleMachine?: boolean },
    ) => {
      trackEvent("provider_add")
      const src = args.source ?? args.name
      const cliArgs = ["provider", "add", src, "--use=false"]
      if (args.source) {
        cliArgs.push("--name", args.name)
      }
      if (args.singleMachine) {
        cliArgs.push("--single-machine")
      }

      // Not withProviderJob: the job outlives this call so the badge stays busy
      // until the wizard's chained provider_init finishes. The opener closes it,
      // via provider_release_job on any path that abandons the install.
      providerJobs.start(args.name, "installing")
      try {
        await runProviderWithStatus(args.name, cliArgs)
        void providerJobs.refreshList()
      } catch (error) {
        const cliError = (error as { cliError?: CLIError }).cliError
        await providerJobs.finish(
          args.name,
          redactCLIError(
            cliError ?? {
              code: "provider_failed",
              message: errorMessage(error),
            },
          ),
        )
        throw error
      } finally {
        providerIcons.invalidateProvider(args.name)
      }
    },
  )

  ipcMain.handle("provider_delete", async (_event, args: { name: string }) => {
    trackEvent("provider_delete")
    await cli.runRaw(["provider", "delete", args.name])
    providerIcons.invalidateProvider(args.name)
    // Drop any retained failure so a re-added provider starts clean.
    providerJobs.clear(args.name)
    void providerJobs.refreshList()
  })

  // Releases a job the caller opened but will not finish - e.g. the wizard
  // installs a provider, then the user skips initialization or closes the
  // dialog. Without this the card would spin on "installing..." indefinitely.
  ipcMain.handle(
    "provider_release_job",
    async (_event, args: { name: string }) => {
      await providerJobs.finish(args.name)
    },
  )

  ipcMain.handle("provider_use", async (_event, args: { name: string }) => {
    await cli.runRaw(["provider", "use", args.name])
    await providerJobs.refreshList()
  })

  // Returns an envelope rather than throwing so a structured cliError survives
  // the IPC boundary. Electron's structured-clone only preserves
  // name/message/stack/cause on Error instances and drops arbitrary
  // own-properties, so a thrown Error with a .cliError attached would lose it.
  ipcMain.handle("provider_init", async (_event, args: { name: string }) => {
    try {
      await withProviderJob(args.name, "initializing", () =>
        runProviderWithStatus(args.name, ["provider", "init", args.name]),
      )
      return { ok: true } as const
    } catch (err) {
      const cliError = (err as { cliError?: CLIError }).cliError
      return {
        ok: false,
        message: redactSensitiveText(errorMessage(err)),
        cliError: cliError ? redactCLIError(cliError) : undefined,
      } as const
    }
  })

  ipcMain.handle(
    "provider_init_streaming",
    async (_event, args: { name: string }) => {
      const cmdId = crypto.randomUUID()
      const win = deps.getMainWindow()

      // Not withProviderJob: the job outlives the handler, closed from onExit.
      providerJobs.start(args.name, "initializing")
      await cli.runStreaming(
        ["provider", "init", args.name],
        (line, stream, meta) => {
          // Status envelopes drive the job registry; everything else is log
          // text for the wizard's output pane.
          if (stream === "stdout") {
            const envelope = parseCliEnvelope(line)
            if (envelope?.kind === "status") {
              const status = redactOperationStatus(
                normalizeOperationStatus(envelope),
              )
              providerJobs.reportStatus(args.name, status)
              return
            }
          }
          const formatted = redactSensitiveText(displayCliLine(line, meta))
          win?.webContents.send("command-progress", {
            commandId: cmdId,
            message: formatted,
            level: meta?.level,
            done: false,
          })
        },
        async (code, cliError) => {
          // Finish first: it refreshes the provider list, so the wizard's
          // done signal can't arrive while the card still reads uninitialized.
          await providerJobs.finish(
            args.name,
            code === 0
              ? undefined
              : redactCLIError(
                  cliError ?? {
                    code: "provider_init_failed",
                    message: `provider init exited with ${code}`,
                  },
                ),
          )
          const exitMsg = redactSensitiveText(
            formatLogLine(`Exit code: ${code}`, code === 0 ? "INFO" : "ERROR"),
          )
          win?.webContents.send("command-progress", {
            commandId: cmdId,
            message: exitMsg,
            level: code === 0 ? "info" : "error",
            success: code === 0,
            cliError: cliError ? redactCLIError(cliError) : undefined,
            done: true,
          })
        },
      )

      return cmdId
    },
  )

  // set-source installs replacement binaries and clears Initialized, since
  // the new binary has not run its init. Chain init so the provider ends up
  // usable rather than sitting in a needs-re-init state the user must notice.
  ipcMain.handle(
    "provider_update",
    async (_event, args: { name: string; tag?: unknown }) => {
      const versionFlags = providerVersionFlags(args.tag)
      await withProviderJob(args.name, "updating", async () => {
        await runProviderWithStatus(args.name, [
          "provider",
          "set-source",
          args.name,
          "--use=false",
          ...versionFlags,
        ])
        await runProviderWithStatus(args.name, ["provider", "init", args.name])
      })
    },
  )

  ipcMain.handle(
    "provider_update_streaming",
    async (_event, args: { name: string; tag?: unknown }) => {
      const versionFlags = providerVersionFlags(args.tag)
      const cmdId = crypto.randomUUID()
      const win = deps.getMainWindow()
      providerJobs.start(args.name, "updating")

      const sendProgress = (message: string, level?: string) => {
        const formatted = redactSensitiveText(formatLogLine(message))
        providerJobs.appendLog(args.name, formatted)
        win?.webContents.send("command-progress", {
          commandId: cmdId,
          message: formatted,
          level,
          done: false,
        })
      }

      const runStep = (cliArgs: string[]): Promise<void> =>
        new Promise((resolve, reject) => {
          cli
            .runStreaming(
              cliArgs,
              (line, stream, meta) => {
                if (stream === "stdout") {
                  const envelope = parseCliEnvelope(line)
                  if (envelope?.kind === "status") {
                    providerJobs.reportStatus(
                      args.name,
                      redactOperationStatus(normalizeOperationStatus(envelope)),
                    )
                    return
                  }
                }
                sendProgress(line, meta?.level)
              },
              (code, cliError) => {
                if (code === 0) {
                  resolve()
                  return
                }
                reject(
                  Object.assign(
                    new Error(
                      cliError?.message ??
                        `${cliArgs.join(" ")} exited with ${code}`,
                    ),
                    { cliError },
                  ),
                )
              },
            )
            .catch(reject)
        })

      void (async () => {
        let failure: CLIError | undefined
        try {
          sendProgress("Downloading provider update", "info")
          await runStep([
            "provider",
            "set-source",
            args.name,
            "--use=false",
            ...versionFlags,
          ])
          sendProgress("Initializing updated provider", "info")
          await runStep(["provider", "init", args.name])
        } catch (error) {
          failure = (error as { cliError?: CLIError }).cliError ?? {
            code: "provider_update_failed",
            message: errorMessage(error),
          }
        }
        providerIcons.invalidateProvider(args.name)
        try {
          await providerJobs.finish(
            args.name,
            failure ? redactCLIError(failure) : undefined,
          )
        } catch (error) {
          failure = {
            code: "provider_refresh_failed",
            message:
              "The provider updated, but its current state could not be refreshed.",
            hint: "Refresh provider status to try again.",
            context: { cause: errorMessage(error) },
          }
          await providerJobs.finish(args.name, redactCLIError(failure))
        }
        win?.webContents.send("command-progress", {
          commandId: cmdId,
          message: redactSensitiveText(
            formatLogLine(
              failure ? "Provider update failed" : "Provider update complete",
              failure ? "ERROR" : "INFO",
            ),
          ),
          level: failure ? "error" : "info",
          success: !failure,
          cliError: failure ? redactCLIError(failure) : undefined,
          done: true,
        })
      })()

      return cmdId
    },
  )

  ipcMain.handle(
    "provider_refresh_state",
    async (_event, args: { name: string }) => {
      try {
        await providerJobs.retryRefresh(args.name)
        return { ok: true } as const
      } catch (error) {
        return { ok: false, message: errorMessage(error) } as const
      }
    },
  )

  ipcMain.handle("provider_available", async () => {
    const names = await cli.run<unknown>(["provider", "list", "--available"])
    if (
      !Array.isArray(names) ||
      names.some((name) => typeof name !== "string" || !name.trim())
    ) {
      throw new Error("Provider catalog returned invalid data.")
    }
    return names
  })

  ipcMain.handle("provider_options", async (_event, args: { name: string }) => {
    return cli.run(["provider", "get", args.name])
  })

  ipcMain.handle(
    "provider_profiles",
    async (_event, args: { name: string }) => {
      return cli.run(["provider", "profile", "list", args.name])
    },
  )

  ipcMain.handle(
    "provider_set_options",
    async (
      _event,
      args: { name: string; options: string[]; singleMachine?: boolean },
    ) => {
      if (
        args.singleMachine !== undefined &&
        typeof args.singleMachine !== "boolean"
      ) {
        throw new Error("Single-machine selection must be a boolean.")
      }
      const cliArgs = ["provider", "set", args.name, "--skip-init"]
      if (args.singleMachine !== undefined) {
        cliArgs.push(`--single-machine=${args.singleMachine}`)
      }
      for (const opt of args.options) {
        cliArgs.push("-o", opt)
      }
      await cli.runRaw(cliArgs)
      if (args.singleMachine !== undefined) {
        state.confirmProviderSingleMachine(args.name, args.singleMachine)
      }
    },
  )

  ipcMain.handle(
    "provider_set_single_machine",
    async (_event, args: { name: string; enabled: boolean }) => {
      await cli.runRaw([
        "provider",
        "set",
        args.name,
        "--skip-init",
        `--single-machine=${args.enabled}`,
      ])
      state.confirmProviderSingleMachine(args.name, args.enabled)
    },
  )

  ipcMain.handle(
    "provider_rename",
    async (_event, args: { name: string; newName: string }) => {
      await cli.runRaw(["provider", "rename", args.name, args.newName])
      providerIcons.invalidateProvider(args.name)
      providerIcons.invalidateProvider(args.newName)
      await providerJobs.refreshList()
    },
  )

  ipcMain.handle(
    "provider_list_versions",
    async (_event, args: { name: string; noCache?: boolean }) =>
      listProviderVersions(cli, args.name, args.noCache ?? false),
  )

  ipcMain.handle(
    "provider_set_version",
    async (_event, args: { name: string; tag?: unknown }) => {
      const versionFlags = providerVersionFlags(args.tag, true)
      // Pinning a version swaps binaries via the same update path, so it
      // clears Initialized and needs the same re-init as a source change.
      await withProviderJob(args.name, "updating", async () => {
        await runProviderWithStatus(args.name, [
          "provider",
          "set-source",
          args.name,
          ...versionFlags,
        ])
        await runProviderWithStatus(args.name, ["provider", "init", args.name])
      })
    },
  )

  ipcMain.handle("provider_check_updates", async () => {
    const out = await checkProviderUpdates(cli, state.providerList())
    providerUpdateCache = out
    providerUpdateCacheCheckedAt = new Date().toISOString()
    return out
  })

  ipcMain.handle("provider_get_update_cache", async () => ({
    updates: providerUpdateCache,
    lastCheckedAt: providerUpdateCacheCheckedAt,
  }))

  function runUpdateCheck(): void {
    void (async () => {
      try {
        providerUpdateCache = await checkProviderUpdates(
          cli,
          state.providerList(),
        )
        providerUpdateCacheCheckedAt = new Date().toISOString()
      } catch {
        // Silently swallow background errors.
      }
    })()
  }

  function scheduleUpdates(): void {
    setInterval(runUpdateCheck, 6 * 60 * 60 * 1000)
  }

  return {
    scheduleProviderUpdateCheck: scheduleUpdates,
    runInitialProviderUpdateCheck: runUpdateCheck,
  }
}
