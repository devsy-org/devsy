import { dialog, ipcMain, type MessageBoxOptions, shell } from "electron"
import type { CLIError } from "../../shared/cli-error.js"
import {
  normalizeOperationStatus,
  parseCliEnvelope,
  runIdentityFromContext,
  runIdFromPayload,
} from "../../shared/cli-error.js"
import type {
  StartupPlan,
  StartupPlanRequest,
} from "../../shared/startup-plan.js"
import type { LogRunExportResult } from "../../shared/workspace-logs.js"
import type { WorkspaceActivity } from "../../shared/workspace-operation.js"
import {
  buildWorkspaceEditArgs,
  buildWorkspaceUpPresentationArgs,
  parseWorkspacePresentationResult,
  presentationFailureFromCliError,
  validateWorkspacePresentationRequest,
  type WorkspacePresentationReply,
  type WorkspacePresentationRequest,
} from "../../shared/workspace-presentation.js"
import { publicProviderName, trackEvent } from "../analytics.js"
import { mainLog } from "../logging.js"
import { sendRendererEvent } from "../renderer-events.js"
import { isTrustedSecretIpcSender } from "../secret-ipc-policy.js"
import { WorkspaceLogError, WorkspaceLogReader } from "../workspace-logs.js"
import { normalizeWorkspaceStatus } from "../workspace-status.js"
import {
  askToTrust,
  TRUST_DECLINED_MESSAGE,
  trustPrompt,
  WORKSPACE_UNTRUSTED,
} from "../workspace-trust.js"
import type { IpcDependencies } from "./dependencies.js"
import {
  cliErrorOrFallback,
  errorMessage,
  secretRequestDenied,
} from "./errors.js"
import {
  createLogSink,
  displayCliLine,
  formatLogLine,
  type ProgressSink,
  redactCLIError,
  redactOperationStatus,
  redactSensitiveText,
} from "./progress.js"

export function registerWorkspaceIpc(
  deps: IpcDependencies,
  secretDocumentURL: string,
) {
  const { cli, state, logStore, pty, workspaceJobs, getMainWindow } = deps

  const tunnelProcesses = new Map<
    string,
    import("node:child_process").ChildProcess
  >()
  // Maps workspaceId -> task id for still-running `up --detach` submissions.
  const activeUpTasks = new Map<string, string>()
  // Serializes the cancel/submit/register sequence per workspace.
  const upSubmitChains = new Map<string, Promise<unknown>>()

  /**
   * Run fn after any prior invocation for the same workspace has settled.
   * Concurrent `up` submissions would otherwise both pass the cancel step
   * before either registers its task, leaving the first one running with no
   * map entry to cancel it by.
   */
  function serializePerWorkspace<T>(
    workspaceId: string,
    fn: () => Promise<T>,
  ): Promise<T> {
    // Chain entries never reject, so a failed run doesn't poison the queue.
    const prev = upSubmitChains.get(workspaceId) ?? Promise.resolve()
    const next = prev.then(fn)
    const settled = next.then(
      () => undefined,
      () => undefined,
    )
    upSubmitChains.set(workspaceId, settled)
    void settled.then(() => {
      if (upSubmitChains.get(workspaceId) === settled) {
        upSubmitChains.delete(workspaceId)
      }
    })
    return next
  }

  /**
   * Cancel a workspace's in-flight `up` task and terminate its status-follow
   * child, awaiting exit so the handle is never dropped while the process is
   * still alive (which would orphan it beyond the reach of any later kill).
   */
  async function cancelActiveUp(workspaceId: string): Promise<void> {
    const taskId = activeUpTasks.get(workspaceId)
    if (taskId) {
      // Retain the mapping until the cancel lands, and let a failure reject.
      await cli.run(["workspace", "operation", "cancel", taskId])
      if (activeUpTasks.get(workspaceId) === taskId) {
        activeUpTasks.delete(workspaceId)
      }
    }

    const tunnelProc = tunnelProcesses.get(workspaceId)
    if (tunnelProc) {
      tunnelProcesses.delete(workspaceId)
      let settled = false
      const tunnelExit = new Promise<void>((resolve) => {
        let timer: ReturnType<typeof setTimeout> | null = setTimeout(() => {
          timer = null
          settled = true
          resolve()
        }, 2000)

        if (tunnelProc.exitCode !== null || tunnelProc.signalCode !== null) {
          if (timer) clearTimeout(timer)
          settled = true
          resolve()
          return
        }
        tunnelProc.once("close", () => {
          if (timer) {
            clearTimeout(timer)
            timer = null
          }
          settled = true
          resolve()
        })
      })
      tunnelProc.kill("SIGTERM")
      await tunnelExit
      // If process did not close in time, forcefully kill and suppress any late callbacks
      if (
        !settled ||
        (tunnelProc.exitCode === null && tunnelProc.signalCode === null)
      ) {
        // Suppress workspace callbacks from the onLine handler
        const suppressWorkspaceFn = (
          tunnelProc as unknown as { _suppressWorkspaceCallbacks?: () => void }
        )._suppressWorkspaceCallbacks
        if (suppressWorkspaceFn) suppressWorkspaceFn()

        // Suppress callbacks at the readline level
        const suppressFn = (
          tunnelProc as unknown as { _suppressCallbacks?: () => void }
        )._suppressCallbacks
        if (suppressFn) suppressFn()

        // Close readline interfaces
        const rlStdout = (
          tunnelProc as unknown as { _rlStdout?: { close: () => void } }
        )._rlStdout
        const rlStderr = (
          tunnelProc as unknown as { _rlStderr?: { close: () => void } }
        )._rlStderr
        if (rlStdout) rlStdout.close()
        if (rlStderr) rlStderr.close()

        // Destroy streams to stop emitting data events
        if (tunnelProc.stdout) {
          tunnelProc.stdout.removeAllListeners()
          tunnelProc.stdout.destroy()
        }
        if (tunnelProc.stderr) {
          tunnelProc.stderr.removeAllListeners()
          tunnelProc.stderr.destroy()
        }

        tunnelProc.removeAllListeners()
        tunnelProc.kill("SIGKILL")
      }
    }
  }

  /**
   * Terminate every desktop-spawned process tied to a workspace and wait for
   * them to actually exit. Called before stop/delete so destructive CLI runs
   * don't race with in-flight children that are still appending to the
   * workspace's log directory.
   */
  async function quiesceWorkspace(workspaceId: string): Promise<void> {
    await serializePerWorkspace(workspaceId, () =>
      quiesceWorkspaceLocked(workspaceId),
    )
  }

  /** Callers must already hold the per-workspace lock. */
  async function quiesceWorkspaceLocked(workspaceId: string): Promise<void> {
    await cancelActiveUp(workspaceId)
    await Promise.all([cli.cancelFor(workspaceId), pty.cancelFor(workspaceId)])
  }

  function forwardWorkspaceStatus(
    commandId: string,
    workspaceId: string,
    line: string,
    stream: "stdout" | "stderr",
  ): boolean {
    if (stream !== "stdout") return false
    const envelope = parseCliEnvelope(line)
    if (envelope?.kind !== "status") return false
    if (!workspaceJobs.owns(workspaceId, commandId)) return true
    const status = redactOperationStatus(normalizeOperationStatus(envelope))
    workspaceJobs.progress(workspaceId, commandId, status)
    sendRendererEvent(deps.getMainWindow, "workspace-status", {
      commandId,
      workspaceId,
      ...status,
    })
    return true
  }

  // ── Workspaces ──
  ipcMain.handle(
    "workspace_startup_plan",
    (_event, args: StartupPlanRequest) => {
      const cliArgs = ["config", "plan", "--workspace-folder", args.folder]
      if (args.config) cliArgs.push("--config", args.config)
      return cli.run<StartupPlan>(cliArgs)
    },
  )

  ipcMain.handle("workspace_list", () => state.workspaceList())
  ipcMain.handle(
    "workspace_snapshot",
    () =>
      deps.workspaceSnapshot?.() ?? {
        workspaces: state.workspaceList(),
        jobs: workspaceJobs.snapshot(),
        revision: workspaceJobs.revision,
      },
  )
  ipcMain.handle("workspace_refresh", (_event, args: { workspaceId: string }) =>
    workspaceJobs.retryRefresh(args.workspaceId),
  )

  ipcMain.handle(
    "workspace_status",
    async (_event, args: { workspaceId: string; recovery?: boolean }) => {
      const cliArgs = [
        "workspace",
        "status",
        args.workspaceId,
        "--result-format",
        "json",
        "--timeout",
        "15s",
      ]
      if (args.recovery) cliArgs.push("--recovery")
      const workspace = state
        .workspaceList()
        .find(({ id }) => id === args.workspaceId)
      if (workspace?.context) cliArgs.push("--context", workspace.context)
      const generation = workspaceJobs.generation(args.workspaceId)
      const raw = await cli.runRaw(cliArgs)
      if (
        !args.recovery &&
        workspace &&
        generation === workspaceJobs.generation(args.workspaceId)
      ) {
        const status = normalizeWorkspaceStatus(raw)
        if (status) state.updateWorkspaceStatus(workspace, status)
      }
      return raw
    },
  )

  ipcMain.handle(
    "workspace_rename",
    async (_event, args: { workspaceId: string; newWorkspaceId: string }) => {
      trackEvent("workspace_rename")
      await cli.runRaw([
        "workspace",
        "rename",
        args.workspaceId,
        args.newWorkspaceId,
      ])
    },
  )

  ipcMain.handle(
    "workspace_desktop_open",
    async (_event, args: { workspaceId: string }) => {
      trackEvent("workspace_desktop_open")
      const result = await cli.run<{ url: string }>([
        "workspace",
        "desktop",
        "open",
        args.workspaceId,
      ])
      await shell.openExternal(result.url)
    },
  )

  ipcMain.handle(
    "workspace_extend",
    async (_event, args: { workspaceId: string; hours: number }) => {
      await cli.runRaw([
        "workspace",
        "expire",
        args.workspaceId,
        "--extend",
        `${args.hours}h`,
      ])
      await deps.refreshWorkspaces?.().catch((error) => {
        mainLog.warn("[workspace-extend] workspace refresh failed", error)
      })
    },
  )

  ipcMain.handle(
    "workspace_edit",
    async (
      _event,
      request: WorkspacePresentationRequest,
    ): Promise<WorkspacePresentationReply> => {
      const invalid = validateWorkspacePresentationRequest(request)
      if (invalid) return { ok: false, ...invalid }
      trackEvent("workspace_edit")
      const context =
        request.context || state.workspaceContext(request.workspaceId)
      try {
        const raw = await cli.run<unknown>(
          buildWorkspaceEditArgs(request, context),
        )
        const result = parseWorkspacePresentationResult(raw)
        if (!result) {
          await deps.refreshWorkspaces?.().catch((error) => {
            mainLog.warn("[workspace-edit] workspace refresh failed", error)
          })
          return {
            ok: false,
            field: "workspace",
            code: "failed",
            message: "Workspace edit returned an unexpected result.",
          }
        }
        const stale =
          result.id !== request.workspaceId ||
          result.uid !== request.expectedUid ||
          result.context !== context
        await deps.refreshWorkspaces?.().catch((error) => {
          mainLog.warn("[workspace-edit] workspace refresh failed", error)
        })
        if (stale) {
          return {
            ok: false,
            field: "workspace",
            code: "stale",
            message: "The workspace changed while saving. Reload and retry.",
          }
        }
        return { ok: true, result }
      } catch (err) {
        const cliError = (err as { cliError?: CLIError }).cliError
        const failure = presentationFailureFromCliError(
          cliError ? redactCLIError(cliError) : undefined,
          redactSensitiveText(errorMessage(err)),
        )
        return {
          ok: false,
          ...failure,
          message: redactSensitiveText(failure.message),
        }
      }
    },
  )

  ipcMain.handle(
    "workspace_set_ide",
    async (_event, args: { workspaceId: string; ide: string }) => {
      trackEvent("workspace_set_ide", {
        ide: args.ide,
      })
      await cli.runRaw(["workspace", "set-ide", args.workspaceId, args.ide])
    },
  )

  // ── Logs ──
  ipcMain.handle(
    "workspace_logs_list",
    async (_event, args: { workspaceId: string }) => {
      return logStore.listLogs(
        state.workspaceContext(args.workspaceId),
        args.workspaceId,
      )
    },
  )

  ipcMain.handle(
    "workspace_log_read",
    async (_event, args: { workspaceId: string; filename: string }) => {
      return logStore.readLog(
        state.workspaceContext(args.workspaceId),
        args.workspaceId,
        args.filename,
      )
    },
  )

  ipcMain.handle(
    "workspace_log_delete",
    async (_event, args: { workspaceId: string; filename: string }) => {
      logStore.deleteLog(
        state.workspaceContext(args.workspaceId),
        args.workspaceId,
        args.filename,
      )
    },
  )

  // Retained build and lifecycle history. The reader owns only its own
  // requests; closing a history view must not touch the task follower.
  const logReader = new WorkspaceLogReader(cli)
  const cancelledAsNull = async <T>(read: Promise<T>): Promise<T | null> => {
    try {
      return await read
    } catch (error) {
      if (error instanceof WorkspaceLogError && error.code === "cancelled")
        return null
      throw error
    }
  }
  ipcMain.handle("workspace_log_runs", (_event, args: unknown) =>
    cancelledAsNull(logReader.runs(args)),
  )
  ipcMain.handle("workspace_log_run_read", (_event, args: unknown) =>
    cancelledAsNull(logReader.read(args)),
  )
  ipcMain.handle("workspace_log_run_cancel", () => logReader.cancel())
  ipcMain.handle("workspace_log_latest_hooks", (_event, args: unknown) =>
    cancelledAsNull(new WorkspaceLogReader(cli).latestRunHooks(args)),
  )
  ipcMain.handle(
    "workspace_log_run_export",
    async (_event, args: unknown): Promise<LogRunExportResult> => {
      const runId =
        args && typeof args === "object"
          ? String((args as { runId?: unknown }).runId ?? "")
          : ""
      const options = {
        defaultPath: `devsy-setup-${runId.slice(0, 8) || "run"}.txt`,
        filters: [{ name: "Text", extensions: ["txt"] }],
      }
      const win = deps.getMainWindow()
      const picked = win
        ? await dialog.showSaveDialog(win, options)
        : await dialog.showSaveDialog(options)
      if (picked.canceled || !picked.filePath) return { status: "canceled" }
      try {
        const done = await logReader.exportRun(args, picked.filePath)
        return { status: "saved", path: picked.filePath, ...done }
      } catch (error) {
        if (error instanceof WorkspaceLogError && error.code === "cancelled")
          return { status: "canceled" }
        throw error
      }
    },
  )

  const runWorkspaceUp = (args: {
    source: string
    workspaceId?: string
    displayName?: string
    sshHostAlias?: string
    provider?: string
    ide?: string
    ideLaunch?: "auto" | "headless" | "skip"
    workspaceFolder?: string
    devcontainer?: string
    prebuildRepository?: string
    platform?: string
    features?: string
    machineProfile?: string
    expiresAfter?: string
    onExpiry?: "stop" | "delete"
    recovery?: boolean
    commandId?: string
  }): { commandId: string; completion: Promise<void> } => {
    trackEvent("workspace_create", {
      provider: publicProviderName(args.provider),
    })
    const cliArgs = ["workspace", "up", args.source]
    if (args.workspaceId) cliArgs.push("--id", args.workspaceId)
    cliArgs.push(...buildWorkspaceUpPresentationArgs(args))
    if (args.provider) cliArgs.push("--provider", args.provider)
    if (args.ide) cliArgs.push("--ide", args.ide)
    if (args.ideLaunch) cliArgs.push("--ide-launch", args.ideLaunch)
    if (args.workspaceFolder)
      cliArgs.push("--workspace-folder", args.workspaceFolder)
    if (args.devcontainer) cliArgs.push("--devcontainer", args.devcontainer)
    if (args.prebuildRepository)
      cliArgs.push("--prebuild-repo", args.prebuildRepository)
    if (args.platform) cliArgs.push("--platform", args.platform)
    if (args.features) cliArgs.push("--features", args.features)
    if (args.machineProfile)
      cliArgs.push("--machine-profile", args.machineProfile)
    if (args.expiresAfter) cliArgs.push("--expires-after", args.expiresAfter)
    if (args.onExpiry) cliArgs.push("--on-expiry", args.onExpiry)
    if (args.recovery) cliArgs.push("--recovery")

    const wsId = args.workspaceId ?? args.source
    const cmdId = args.commandId ?? crypto.randomUUID()
    const activity = args.workspaceId ? "creating" : "starting"
    const generation = workspaceJobs.start(wsId, activity, cmdId)
    const completion = runDetachedUp({
      wsId,
      cmdId,
      generation,
      cliArgs,
      prepare: () => cancelActiveUp(wsId),
    })
    return { commandId: cmdId, completion }
  }

  type DetachedUpRun = {
    wsId: string
    cmdId: string
    generation: number
    cliArgs: string[]
    /** Runs under the per-workspace lock, before the task is submitted. */
    prepare: () => Promise<void>
  }

  /**
   * Submits `workspace up --detach` and follows its task. Shared by create,
   * start, rebuild and reset so task ownership, cancellation and result
   * handling live in one place.
   */
  function runDetachedUp(run: DetachedUpRun): Promise<void> {
    const { wsId, cmdId, generation, cliArgs } = run
    const started = performance.now()
    const timing = (stage: string) =>
      mainLog.debug(
        `[workspace-operation] ${cmdId} ${stage} ${Math.round(performance.now() - started)}ms`,
      )
    timing("accepted")
    let failureSink = createLogSink(deps.getMainWindow, cmdId)
    return (async () => {
      const logPath = logStore.createLogFile(state.workspaceContext(wsId), wsId)
      const sink = createLogSink(
        deps.getMainWindow,
        cmdId,
        (line) => logStore.appendLog(logPath, line),
        () => logStore.closeLog(logPath),
      )

      failureSink = sink
      const finishUp = async (
        line: string,
        extra: Parameters<ProgressSink["done"]>[1],
        error?: string,
      ) => {
        if (extra?.cliError)
          workspaceJobs.setFailure(wsId, cmdId, redactCLIError(extra.cliError))
        const flushError = await sink.done(line, extra)
        await workspaceJobs.finish(wsId, generation, error, flushError)
      }

      workspaceJobs.phase(wsId, cmdId, "Closing connections")
      await serializePerWorkspace(wsId, async () => {
        // Tear down any prior run for this workspace before starting a new
        // one.
        let taskId: string
        try {
          await run.prepare()
          timing("shutdown-complete")
          workspaceJobs.phase(wsId, cmdId, "Launching command")
          timing("cli-launch")
          // Submit: returns immediately with the background task's id.
          const submitted = await cli.run<{
            kind: string
            id: string
            runId?: string
          }>([...cliArgs, "--require-trust", "--detach"])
          if (!submitted?.id) {
            throw new Error("workspace up --detach returned no task id")
          }
          taskId = submitted.id
          workspaceJobs.setRun(wsId, cmdId, {
            runId: runIdFromPayload(submitted),
          })
        } catch (error) {
          const safe = redactCLIError(cliErrorOrFallback(error, "up_failed"))
          await finishUp(
            formatLogLine(safe.message, "ERROR"),
            {
              level: "error",
              success: false,
              cliError: safe,
            },
            safe.message,
          )
          return cmdId
        }
        activeUpTasks.set(wsId, taskId)

        // A newer submission may already own the entry and must stay cancellable.
        const releaseTask = () => {
          if (activeUpTasks.get(wsId) === taskId) {
            activeUpTasks.delete(wsId)
          }
        }

        let firstProgress = true
        let signalledDone = false
        let suppressCallbacks = false
        let child: import("node:child_process").ChildProcess
        const asksForTrust = (code?: string) =>
          code === WORKSPACE_UNTRUSTED && !cliArgs.includes("--trust")
        const failTask = (safe: CLIError, line: string) => {
          const fail = (message: string) =>
            finishUp(
              formatLogLine(message, "ERROR"),
              {
                level: "error",
                success: false,
                cliError: { ...safe, message, hint: undefined },
              },
              message,
            )
          const prompt = cliArgs.includes("--trust") ? null : trustPrompt(safe)
          if (prompt) {
            void retryWhenTrusted(run, prompt, sink, fail)
            return
          }
          void finishUp(
            line,
            { level: "error", success: false, cliError: safe },
            safe.message,
          )
        }
        try {
          child = await cli.runStreaming(
            ["workspace", "operation", "logs", taskId, "--follow"],
            (line, stream, meta) => {
              if (
                signalledDone ||
                suppressCallbacks ||
                !workspaceJobs.owns(wsId, cmdId)
              )
                return

              if (firstProgress) {
                timing("first-progress")
                firstProgress = false
              }
              // Structured NDJSON envelopes only ever appear on stdout; stderr
              // carries freeform zap log lines.
              const envelope =
                stream === "stdout" ? parseCliEnvelope(line) : undefined

              if (envelope?.kind === "status") {
                const status = redactOperationStatus(
                  normalizeOperationStatus(envelope),
                )
                if (asksForTrust(status.error?.code)) return
                workspaceJobs.progress(wsId, cmdId, status)
                sendRendererEvent(deps.getMainWindow, "workspace-status", {
                  commandId: cmdId,
                  workspaceId: wsId,
                  ...status,
                })
                return
              }

              if (!envelope && asksForTrust(meta?.cliError?.code)) return

              const formatted = displayCliLine(line, meta)

              if (envelope?.kind === "result") {
                signalledDone = true
                workspaceJobs.setRun(wsId, cmdId, {
                  runId: runIdFromPayload(envelope),
                })
                releaseTask()
                timing("completed")
                void finishUp(formatted, { success: true })
                return
              }

              if (envelope?.kind === "error") {
                signalledDone = true
                workspaceJobs.setRun(
                  wsId,
                  cmdId,
                  runIdentityFromContext(envelope.context),
                )
                releaseTask()
                const safe = redactCLIError({
                  code: envelope.code ?? "up_failed",
                  message: envelope.message,
                  hint: envelope.hint,
                  context: envelope.context,
                })
                failTask(safe, formatted)
                return
              }

              if (!sink.line(formatted)) return logStore.onDrain(logPath)
            },
            (_code, cliError) => {
              // No releaseTask: the follower dying says nothing about the
              // detached worker, and would orphan a still-running task.
              if (tunnelProcesses.get(wsId) === child) {
                tunnelProcesses.delete(wsId)
              }
              if (
                signalledDone ||
                suppressCallbacks ||
                !workspaceJobs.owns(wsId, cmdId)
              )
                return
              if (cliError?.code === WORKSPACE_UNTRUSTED) {
                signalledDone = true
                workspaceJobs.setRun(
                  wsId,
                  cmdId,
                  runIdentityFromContext(cliError.context),
                )
                releaseTask()
                const safe = redactCLIError(cliError)
                failTask(safe, formatLogLine(safe.message, "ERROR"))
                return
              }
              // A follower exiting is not evidence that the detached task finished.
              void reconcileDetachedTask(
                wsId,
                cmdId,
                generation,
                taskId,
                sink,
                releaseTask,
                cliError,
              )
            },
            wsId,
          )
          ;(
            child as unknown as { _suppressWorkspaceCallbacks?: () => void }
          )._suppressWorkspaceCallbacks = () => {
            suppressCallbacks = true
          }
        } catch {
          // A failed follower does not prove that the detached task failed.
          // Keep its cancellation handle and reconcile from persisted task state.
          void reconcileDetachedTask(
            wsId,
            cmdId,
            generation,
            taskId,
            sink,
            releaseTask,
          )
          return cmdId
        }
        tunnelProcesses.set(wsId, child)

        return cmdId
      })
    })().catch(async (error) => {
      const safe = redactCLIError(cliErrorOrFallback(error, "up_failed"))
      let flushError: string | undefined
      if (workspaceJobs.owns(wsId, cmdId)) {
        flushError = await failureSink.done(
          formatLogLine(safe.message, "ERROR"),
          {
            success: false,
            level: "error",
            cliError: safe,
          },
        )
      }
      await workspaceJobs.finish(wsId, generation, safe.message, flushError)
    })
  }
  async function wasRemoved(wsId: string, cmdId: string): Promise<boolean> {
    if (workspaceJobs.get(wsId)?.activity !== "creating") return false
    try {
      const list = await cli.run<{ id: string }[]>(["workspace", "list"])
      return (
        workspaceJobs.owns(wsId, cmdId) &&
        !(list ?? []).some((workspace) => workspace.id === wsId)
      )
    } catch {
      return false
    }
  }

  async function retryWhenTrusted(
    run: DetachedUpRun,
    prompt: MessageBoxOptions,
    sink: ProgressSink,
    fail: (message: string) => Promise<void>,
  ): Promise<void> {
    const { wsId, cmdId } = run
    workspaceJobs.phase(wsId, cmdId, "Waiting for your answer")
    const trusted = await askToTrust(deps.getMainWindow(), prompt).catch(
      (error) => {
        mainLog.warn("[workspace-operation] trust prompt failed", error)
        return false
      },
    )
    if (!workspaceJobs.owns(wsId, cmdId)) return sink.close()
    if (!trusted) {
      if (!(await wasRemoved(wsId, cmdId))) return fail(TRUST_DECLINED_MESSAGE)
      await sink.done(formatLogLine(TRUST_DECLINED_MESSAGE, "ERROR"), {
        level: "error",
        success: false,
        cliError: {
          code: WORKSPACE_UNTRUSTED,
          message: TRUST_DECLINED_MESSAGE,
        },
      })
      if (workspaceJobs.owns(wsId, cmdId)) workspaceJobs.clear(wsId)
      return
    }
    await sink.close()
    await runDetachedUp({
      ...run,
      cliArgs: [...run.cliArgs, "--trust"],
      prepare: async () => {},
    })
  }
  ipcMain.handle(
    "workspace_up",
    (event, args: Parameters<typeof runWorkspaceUp>[0]) => {
      if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
        return secretRequestDenied
      return runWorkspaceUp(args).commandId
    },
  )

  async function reconcileDetachedTask(
    wsId: string,
    commandId: string,
    generation: number,
    taskId: string,
    sink: ProgressSink,
    release: () => void,
    followed?: CLIError,
  ): Promise<void> {
    while (
      workspaceJobs.owns(wsId, commandId) &&
      workspaceJobs.get(wsId)?.state === "running"
    ) {
      try {
        const raw = await cli.runRaw([
          "workspace",
          "operation",
          "status",
          taskId,
          "--result-format",
          "json",
        ])
        if (!workspaceJobs.owns(wsId, commandId)) return
        for (const line of raw.split("\n")) {
          const envelope = parseCliEnvelope(line)
          if (envelope?.kind === "result") {
            workspaceJobs.setRun(wsId, commandId, {
              runId: runIdFromPayload(envelope),
            })
            release()
            const flushError = await sink.done(formatLogLine("Completed"), {
              success: true,
            })
            await workspaceJobs.finish(wsId, generation, undefined, flushError)
            return
          }
          if (envelope?.kind === "status")
            workspaceJobs.progress(
              wsId,
              commandId,
              redactOperationStatus(normalizeOperationStatus(envelope)),
            )
        }
      } catch {
        // task get can also fail because the store/CLI is unavailable. Only a
        // persisted terminal task state authorizes declaring the worker failed.
        try {
          const tasks = await cli.run<
            Array<{
              id: string
              status: string
              error?: string
              errorCode?: string
              errorContext?: Record<string, string>
              runId?: string
            }>
          >(["workspace", "operation", "list"])
          const task = tasks.find((task) => task.id === taskId)
          if (
            task?.status === "failed" &&
            workspaceJobs.owns(wsId, commandId)
          ) {
            workspaceJobs.setRun(wsId, commandId, {
              runId: runIdFromPayload(task),
            })
            release()
            const safe = redactCLIError(
              followed && followed.code === task.errorCode
                ? followed
                : {
                    code: task.errorCode ?? "up_failed",
                    message: task.error || "Workspace task failed",
                    context: task.errorContext,
                  },
            )
            workspaceJobs.setFailure(wsId, commandId, safe)
            const flushError = await sink.done(
              formatLogLine(safe.message, "ERROR"),
              {
                success: false,
                cliError: safe,
              },
            )
            await workspaceJobs.finish(
              wsId,
              generation,
              safe.message,
              flushError,
            )
            return
          }
        } catch {
          /* Keep the operation and cancellation handle while unavailable. */
        }
        workspaceJobs.phase(
          wsId,
          commandId,
          "Progress unavailable, checking task",
        )
      }
      await new Promise((resolve) => setTimeout(resolve, 3000))
    }
  }

  type WorkspaceActionSource = "renderer" | "tray"
  type StopWorkspaceArgs = {
    workspaceId: string
    commandId?: string
  }

  function startWorkspaceAction(
    args: StopWorkspaceArgs,
    activity: WorkspaceActivity,
    cliArgs: string[],
    source: WorkspaceActionSource = "renderer",
  ): { commandId: string; completion: Promise<void> } {
    const commandId = args.commandId ?? crypto.randomUUID()
    const generation = workspaceJobs.start(
      args.workspaceId,
      activity,
      commandId,
    )
    const started = performance.now()
    const timing = (stage: string) =>
      mainLog.debug(
        `[workspace-operation] ${commandId} ${stage} ${Math.round(performance.now() - started)}ms`,
      )
    trackEvent(
      `workspace_${{ stopping: "stop", deleting: "delete", rebuilding: "rebuild", resetting: "reset", starting: "up", creating: "create" }[activity]}`,
      { source },
    )
    timing("accepted")
    const completion = (async () => {
      let sink: ProgressSink | undefined
      try {
        workspaceJobs.phase(args.workspaceId, commandId, "Closing connections")
        await quiesceWorkspace(args.workspaceId)
        timing("shutdown-complete")
        const logPath = logStore.createLogFile(
          state.workspaceContext(args.workspaceId),
          args.workspaceId,
        )
        sink = createLogSink(
          deps.getMainWindow,
          commandId,
          (line) => logStore.appendLog(logPath, line),
          () => logStore.closeLog(logPath),
        )
        const progressSink = sink
        workspaceJobs.phase(args.workspaceId, commandId, "Launching command")
        timing("cli-launch")
        let firstProgress = true
        await new Promise<void>((resolve, reject) => {
          void cli
            .runStreaming(
              cliArgs,
              (line, stream, meta) => {
                if (!workspaceJobs.owns(args.workspaceId, commandId)) return
                if (firstProgress) {
                  timing("first-progress")
                  firstProgress = false
                }
                if (
                  forwardWorkspaceStatus(
                    commandId,
                    args.workspaceId,
                    line,
                    stream,
                  )
                )
                  return
                if (!progressSink.line(displayCliLine(line, meta)))
                  return logStore.onDrain(logPath)
              },
              (code, cliError) => {
                if (code === 0) resolve()
                else
                  reject(
                    Object.assign(
                      new Error(
                        cliError?.message ?? `Command exited with code ${code}`,
                      ),
                      { cliError },
                    ),
                  )
              },
              args.workspaceId,
            )
            .catch(reject)
        })
        timing("completed")
        const flushError = await sink
          .done(formatLogLine("Completed"), { success: true })
          .catch((error) => {
            mainLog.warn("[workspace-operation] log flush failed", error)
            return undefined
          })
        await workspaceJobs.finish(
          args.workspaceId,
          generation,
          undefined,
          flushError,
        )
        timing("reconciled")
      } catch (error) {
        const cliError = redactCLIError(
          cliErrorOrFallback(error, "workspace_operation_failed"),
        )
        const flushError = await sink
          ?.done(formatLogLine(cliError.message, "ERROR"), {
            success: false,
            level: "error",
            cliError,
          })
          .catch(() => undefined)
        await workspaceJobs.finish(
          args.workspaceId,
          generation,
          cliError.message,
          flushError,
        )
        throw error
      }
    })()
    // IPC acknowledges acceptance. All subsequent errors live in the shared job.
    void completion.catch(() => {})
    return { commandId, completion }
  }

  /** Rebuild and reset: a detached up, so run identity reaches the job. */
  function startWorkspaceUp(
    args: StopWorkspaceArgs,
    activity: "rebuilding" | "resetting",
    flag: "--recreate" | "--reset",
  ): { commandId: string; completion: Promise<void> } {
    const commandId = args.commandId ?? crypto.randomUUID()
    const generation = workspaceJobs.start(
      args.workspaceId,
      activity,
      commandId,
    )
    trackEvent(`workspace_${activity === "rebuilding" ? "rebuild" : "reset"}`, {
      source: "renderer",
    })
    const completion = runDetachedUp({
      wsId: args.workspaceId,
      cmdId: commandId,
      generation,
      cliArgs: ["workspace", "up", args.workspaceId, flag],
      prepare: () => quiesceWorkspaceLocked(args.workspaceId),
    })
    return { commandId, completion }
  }

  function startWorkspaceStop(
    args: StopWorkspaceArgs,
    source: WorkspaceActionSource,
  ) {
    return startWorkspaceAction(
      args,
      "stopping",
      ["workspace", "stop", args.workspaceId],
      source,
    )
  }
  ipcMain.handle(
    "workspace_stop",
    (_event, args: StopWorkspaceArgs) =>
      startWorkspaceStop(args, "renderer").commandId,
  )
  ipcMain.handle(
    "workspace_delete",
    (_event, args: StopWorkspaceArgs) =>
      startWorkspaceAction(args, "deleting", [
        "workspace",
        "delete",
        args.workspaceId,
        "--force",
      ]).commandId,
  )
  ipcMain.handle("workspace_rebuild", (event, args: StopWorkspaceArgs) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    return startWorkspaceUp(args, "rebuilding", "--recreate").commandId
  })
  ipcMain.handle("workspace_reset", (event, args: StopWorkspaceArgs) => {
    if (!isTrustedSecretIpcSender(event, getMainWindow(), secretDocumentURL))
      return secretRequestDenied
    return startWorkspaceUp(args, "resetting", "--reset").commandId
  })

  return {
    tunnelProcesses,
    workspaceActions: {
      async stop(workspaceId: string): Promise<void> {
        const { completion } = await startWorkspaceStop({ workspaceId }, "tray")
        await completion
      },
      async start(workspaceId: string): Promise<void> {
        await runWorkspaceUp({
          source: workspaceId,
          commandId: crypto.randomUUID(),
        }).completion
      },
    },
  }
}
