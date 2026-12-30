import { existsSync } from "node:fs"
import { homedir } from "node:os"
import { join } from "node:path"
import { watch } from "chokidar"
import type { BrowserWindow } from "electron"
import type { WorkspaceJob } from "../shared/workspace-operation.js"
import type { CliRunner } from "./cli.js"
import type { DaemonClient } from "./daemon-client.js"
import { mainLog } from "./logging.js"
import type { ProviderJobs } from "./provider-jobs.js"
import { sendRendererEvent } from "./renderer-events.js"
import {
  type DaemonState,
  type Machine,
  type Workspace,
  type WorkspaceRef,
  workspaceKey,
} from "./state.js"
import type { WorkspaceJobs } from "./workspace-jobs.js"
import { normalizeWorkspaceStatus } from "./workspace-status.js"
import {
  type ReportedTask,
  type StreamEvent,
  type StreamedWorkspace,
  WorkspaceStream,
} from "./workspace-stream.js"

const WORKSPACE_POLL_INTERVAL_MS = 3000
const WORKSPACE_STATUS_INTERVAL_MS = 10_000
const STATUS_BACKOFF_MAX_MS = 300_000
const STATUS_PUBLISH_DELAY_MS = 250
const PROVIDER_FALLBACK_INTERVAL_MS = 30_000
interface WatcherDeps {
  onContextConfigChange?: () => void
  cli: CliRunner
  daemon?: DaemonClient
  state: DaemonState
  getMainWindow: () => BrowserWindow | null
  providerJobs: ProviderJobs
  workspaceJobs: WorkspaceJobs
  agentTasks?: AgentTaskSink
}

export interface AgentTaskSink {
  setContext: (context: string) => void
  apply: (context: string, workspace: string, reported: ReportedTask[]) => void
  forget: (context: string, workspace: string) => void
  retain: (context: string, workspaces: string[]) => void
  follow: (streaming: boolean) => void
}

export interface WorkspaceSnapshot {
  revision: number
  workspaces: Workspace[]
  jobs: Record<string, WorkspaceJob>
  loadError?: string
}

interface StreamStatus {
  workspace: StreamedWorkspace
  fallback?: { state: string; statusError?: string }
}

interface ContextEntry {
  name: string
  default?: boolean
}

export interface ProviderEntry {
  config: {
    name?: string
    version?: string
    icon?: string
    iconDark?: string
    iconRevision?: string
    description?: string
    source?: Record<string, unknown>
    options?: Record<string, unknown>
    optionGroups?: unknown[]
  }
  state?: { initialized?: boolean; singleMachine?: boolean }
  status?: string
  default?: boolean
  deprecated?: boolean
  needsDevsy?: string
}

export function isIgnoredWatchPath(
  path: string,
  stats?: { isSocket(): boolean },
): boolean {
  return (
    /[\\/]logs[\\/]/.test(path) ||
    path.endsWith(".sock") ||
    (stats?.isSocket() ?? false)
  )
}

const CLI_UNAVAILABLE =
  "Devsy's command line tool could not be started. Reinstall Devsy, then try again."

function loadErrorMessage(error: unknown): string {
  const cliMessage = (error as { cliError?: { message?: string } } | null)
    ?.cliError?.message
  if (cliMessage) return cliMessage
  const message = error instanceof Error ? error.message : String(error)
  return /^spawn .+ (ENOENT|EACCES)$/.test(message) ? CLI_UNAVAILABLE : message
}

export function isContextConfigPath(path: string): boolean {
  return path === join(homedir(), ".devsy", "config.yaml")
}

export function parseProviderEntries(raw: Record<string, ProviderEntry>) {
  return Object.values(raw).map((entry) => ({
    name: entry.config.name ?? "",
    version: entry.config.version ?? "",
    icon: entry.config.icon ?? "",
    iconDark: entry.config.iconDark ?? "",
    iconRevision: entry.config.iconRevision ?? "",
    description: entry.config.description ?? "",
    source: entry.config.source ?? {},
    options: entry.config.options ?? {},
    optionGroups: entry.config.optionGroups ?? [],
    isDefault: entry.default ?? false,
    deprecated: entry.deprecated ?? false,
    ...(entry.needsDevsy ? { needsDevsy: entry.needsDevsy } : {}),
    status: entry.status ?? "not_initialized",
    state: {
      initialized: entry.state?.initialized ?? false,
      singleMachine: entry.state?.singleMachine ?? false,
    },
  }))
}

export class Watcher {
  private pollTimer: ReturnType<typeof setInterval> | null = null
  private workspaceStatusTimer: ReturnType<typeof setInterval> | null = null
  private fsWatcher: ReturnType<typeof watch> | null = null
  private workspaceRevision = 0
  private workspaceLoadError: string | undefined
  private providerLoadError: string | undefined
  private machineLoadError: string | undefined
  private contextLoadError: string | undefined
  private polling = false
  private pollQueued = false
  private providerPollQueued = false
  private providerPolledAt = 0
  // Serializes pollProviders so a manual refreshProviders() can never
  // overlap a scheduled poll; each queued call is guaranteed a fresh read
  // that starts after it was requested.
  private providerPollChain: Promise<void> = Promise.resolve()
  // Same serialization for pollWorkspaces, so a manual refreshWorkspaces()
  // (e.g. after a delete finishes) can't overlap a scheduled poll.
  private workspacePollChain: Promise<void> = Promise.resolve()
  private workspaceStatusChain: Promise<void> = Promise.resolve()
  private workspaceStatusPolling = false
  private statusFailures = new Map<string, { count: number; retryAt: number }>()

  private stream: WorkspaceStream | null = null
  private streamLive = false
  private streamed = new Map<string, StreamStatus>()

  constructor(private deps: WatcherDeps) {}

  start(): Promise<void> {
    this.pollTimer = setInterval(() => {
      if (this.windowActive()) this.schedulePoll(this.providersStale())
      else this.retryReconcilingJobs()
    }, WORKSPACE_POLL_INTERVAL_MS)
    this.workspaceStatusTimer = setInterval(
      () => this.scheduleWorkspaceStatusPoll(),
      WORKSPACE_STATUS_INTERVAL_MS,
    )

    const devsyDir = join(homedir(), ".devsy")
    if (existsSync(devsyDir)) {
      this.fsWatcher = watch(devsyDir, {
        ignoreInitial: true,
        ignored: isIgnoredWatchPath,
        awaitWriteFinish: { stabilityThreshold: 500 },
      })
      this.fsWatcher.on("all", (_event, path) => {
        if (isContextConfigPath(path)) this.deps.onContextConfigChange?.()
        this.schedulePoll()
      })
      this.fsWatcher.on("error", (error) =>
        mainLog.warn("Devsy directory watcher failed", error),
      )
    }

    return this.pollOnce().then(async () => {
      await this.refreshWorkspaceStatuses()
      this.startStream()
    })
  }

  private startStream(): void {
    if (!this.pollTimer) return
    this.stream = new WorkspaceStream(
      () => this.deps.cli.stream(["workspace", "watch", "--exit-with-stdin"]),
      {
        event: (event) => this.onStreamEvent(event),
        down: () => this.onStreamDown(),
      },
    )
    this.stream.start()
  }

  private onStreamEvent(event: StreamEvent): void {
    switch (event.kind) {
      case "workspace":
        this.onStreamedWorkspace(event.workspace)
        break
      case "workspaceRemoved":
        this.streamed.delete(workspaceKey(event))
        if (this.deps.state.updateWorkspaceStatus(event, "NotFound"))
          this.broadcastWorkspaces()
        this.deps.agentTasks?.forget(event.context, event.id)
        this.schedulePoll(false)
        break
      case "agentTasks":
        this.deps.agentTasks?.apply(event.context, event.workspace, event.tasks)
        break
      case "synced": {
        this.streamLive = true
        const context = this.deps.state.currentContext()
        const ids = [...this.streamed.values()].flatMap(({ workspace }) =>
          workspace.context === context ? [workspace.id] : [],
        )
        this.deps.agentTasks?.retain(context, ids)
        this.deps.agentTasks?.follow(true)
        break
      }
    }
  }

  private onStreamedWorkspace(workspace: StreamedWorkspace): void {
    const key = workspaceKey(workspace)
    const status = { workspace }
    this.streamed.set(key, status)
    const listed = this.deps.state
      .workspaceList()
      .some((ws) => workspaceKey(ws) === key)
    if (!listed) this.schedulePoll(false)
    else if (this.applyStreamedStatus(status)) this.broadcastWorkspaces()
    if (workspace.state && !workspace.statusError)
      this.statusFailures.delete(key)
  }

  private applyStreamedStatus({ workspace, fallback }: StreamStatus): boolean {
    return this.deps.state.updateWorkspaceStatus(
      workspace,
      fallback?.state ?? workspace.state,
      fallback ? fallback.statusError : workspace.statusError,
    )
  }

  private applyStreamedStatuses(): boolean {
    let changed = false
    for (const status of this.streamed.values()) {
      changed = this.applyStreamedStatus(status) || changed
    }
    return changed
  }

  private onStreamDown(): void {
    this.streamLive = false
    let changed = false
    for (const { workspace } of this.streamed.values()) {
      changed =
        this.deps.state.updateWorkspaceStatus(
          workspace,
          undefined,
          "Workspace status stream disconnected",
        ) || changed
    }
    this.streamed.clear()
    if (changed) this.broadcastWorkspaces()
    this.deps.agentTasks?.follow(false)
  }

  stop(): void {
    this.stream?.stop()
    this.stream = null
    if (this.pollTimer) {
      clearInterval(this.pollTimer)
      this.pollTimer = null
    }
    if (this.workspaceStatusTimer) {
      clearInterval(this.workspaceStatusTimer)
      this.workspaceStatusTimer = null
    }
    if (this.fsWatcher) {
      this.fsWatcher.close()
      this.fsWatcher = null
    }
  }

  private providersStale(): boolean {
    return (
      !this.fsWatcher ||
      this.providerLoadError !== undefined ||
      Date.now() - this.providerPolledAt >= PROVIDER_FALLBACK_INTERVAL_MS
    )
  }

  private schedulePoll(providers = true): void {
    if (this.polling) {
      this.pollQueued = true
      this.providerPollQueued ||= providers
      return
    }
    this.pollOnce(providers)
  }

  private async pollOnce(providers = true): Promise<void> {
    this.polling = true
    try {
      await Promise.allSettled([
        this.queueWorkspacePoll(),
        providers ? this.queueProviderPoll() : undefined,
        this.pollMachines(),
        this.pollContexts(),
      ])
      this.retryReconcilingJobs()
    } finally {
      this.polling = false
      if (this.pollQueued) {
        const queuedProviders = this.providerPollQueued
        this.pollQueued = false
        this.providerPollQueued = false
        this.schedulePoll(queuedProviders)
      }
    }
  }

  private retryReconcilingJobs(): void {
    for (const [id, job] of Object.entries(
      this.deps.workspaceJobs.snapshot(),
    )) {
      if (job.state === "reconciling" && job.refreshError)
        void this.deps.workspaceJobs.retryRefresh(id)
    }
  }

  private async queryWithFallback<T>(
    daemonFn: (() => Promise<T>) | undefined,
    cliFn: () => Promise<T>,
  ): Promise<T> {
    if (daemonFn) {
      try {
        return await daemonFn()
      } catch {
        // Daemon unavailable, fall through to CLI
      }
    }
    return cliFn()
  }

  /** Re-read the workspace list from disk now, without waiting for the next scheduled poll. */
  async refreshWorkspaces(): Promise<void> {
    await this.queueWorkspacePoll(true)
  }

  async reload(): Promise<void> {
    await Promise.allSettled([
      this.queueWorkspacePoll(),
      this.queueProviderPoll(),
      this.pollMachines(),
      this.pollContexts(),
    ])
  }

  async refreshWorkspaceStatus(workspaceId: string): Promise<void> {
    await this.queueWorkspaceStatusPoll([workspaceId], true)
  }

  async refreshWorkspaceStatuses(): Promise<void> {
    await this.queueWorkspaceStatusPoll()
  }

  private windowActive(): boolean {
    const win = this.deps.getMainWindow()
    return (
      win !== null &&
      !win.isDestroyed() &&
      win.isVisible() &&
      !win.isMinimized()
    )
  }

  private scheduleWorkspaceStatusPoll(): void {
    if (this.workspaceStatusPolling || !this.windowActive()) return
    this.workspaceStatusPolling = true
    void this.queueWorkspaceStatusPoll(undefined, false, true)
  }

  private queueWorkspaceStatusPoll(
    workspaceIds?: string[],
    strict = false,
    scheduled = false,
  ): Promise<void> {
    const run = this.workspaceStatusChain.then(() =>
      this.pollWorkspaceStatuses(workspaceIds, strict, scheduled),
    )
    this.workspaceStatusChain = run.catch(() => {})
    return run
  }

  private statusBackoffElapsed(id: string): boolean {
    const failure = this.statusFailures.get(id)
    return !failure || Date.now() >= failure.retryAt
  }

  private recordStatusFailure(id: string): void {
    const count = (this.statusFailures.get(id)?.count ?? 0) + 1
    const delay = Math.min(
      STATUS_BACKOFF_MAX_MS,
      WORKSPACE_STATUS_INTERVAL_MS * 2 ** count,
    )
    this.statusFailures.set(id, { count, retryAt: Date.now() + delay })
  }

  private async pollWorkspaceStatuses(
    workspaceIds?: string[],
    strict = false,
    scheduled = false,
  ): Promise<void> {
    this.workspaceStatusPolling = true
    let publish: ReturnType<typeof setTimeout> | undefined
    try {
      const listed = this.deps.state.workspaceList()
      const requested = workspaceIds
        ? workspaceIds.map((id) => listed.find((ws) => ws.id === id) ?? { id })
        : listed
      const workspaces = scheduled
        ? requested.filter((workspace) => {
            const key = workspaceKey(workspace)
            const streamed = this.streamed.get(key)?.workspace
            return (
              !(this.streamLive && streamed?.state && !streamed.statusError) &&
              this.statusBackoffElapsed(key)
            )
          })
        : requested
      const concurrency = 6
      let next = 0
      const worker = async (): Promise<void> => {
        while (next < workspaces.length) {
          const workspace = workspaces[next++]
          if (await this.refreshStatus(workspace, strict))
            publish ??= setTimeout(() => {
              publish = undefined
              this.broadcastWorkspaces()
            }, STATUS_PUBLISH_DELAY_MS)
        }
      }
      await Promise.all(
        Array.from(
          { length: Math.min(concurrency, workspaces.length) },
          worker,
        ),
      )
    } finally {
      if (publish) {
        clearTimeout(publish)
        this.broadcastWorkspaces()
      }
      this.workspaceStatusPolling = false
    }
  }

  private async refreshStatus(
    workspace: WorkspaceRef,
    strict: boolean,
  ): Promise<boolean> {
    const { id } = workspace
    const key = workspaceKey(workspace)
    const streamed = this.streamed.get(key)
    const generation = this.deps.workspaceJobs.generation(id)
    try {
      const raw = await this.readWorkspaceStatus(workspace)
      if (generation !== this.deps.workspaceJobs.generation(id)) {
        if (strict)
          throw new Error("Workspace operation changed during refresh")
        return false
      }
      if (streamed !== this.streamed.get(key)) return false
      const status = normalizeWorkspaceStatus(raw)
      if (!status) throw new Error("Workspace status unavailable")
      this.statusFailures.delete(key)
      if (streamed) streamed.fallback = { state: status }
      return this.deps.state.updateWorkspaceStatus(workspace, status)
    } catch (error) {
      if (strict) throw error
      if (streamed !== this.streamed.get(key)) return false
      this.recordStatusFailure(key)
      const message = loadErrorMessage(error)
      if (streamed?.fallback) streamed.fallback.statusError = message
      return this.deps.state.updateWorkspaceStatus(
        workspace,
        undefined,
        message,
      )
    }
  }

  private readWorkspaceStatus({ id, context }: WorkspaceRef): Promise<string> {
    const daemon = this.deps.daemon
    return this.queryWithFallback(
      daemon
        ? async () => {
            const raw = await daemon.workspaceStatus(id)
            if (context && JSON.parse(raw)?.context !== context)
              throw new Error("Workspace context changed during refresh")
            return raw
          }
        : undefined,
      () =>
        this.deps.cli.runRaw([
          "workspace",
          "status",
          id,
          "--result-format",
          "json",
          "--timeout",
          "15s",
          ...(context ? ["--context", context] : []),
        ]),
    )
  }

  private queueWorkspacePoll(strict = false): Promise<void> {
    const run = this.workspacePollChain.then(() => this.pollWorkspaces(strict))
    this.workspacePollChain = run.catch(() => {})
    return run
  }

  private async pollWorkspaces(strict = false): Promise<void> {
    const generation = this.deps.workspaceJobs.epoch
    const daemon = this.deps.daemon
    try {
      const workspaces = await this.queryWithFallback(
        daemon
          ? () => daemon.listWorkspaces<Workspace[]>({ fresh: strict })
          : undefined,
        () =>
          this.deps.cli.run<Workspace[]>([
            "workspace",
            "list",
            "--skip-platform",
          ]),
      )
      if (generation !== this.deps.workspaceJobs.epoch) {
        if (strict)
          throw new Error("Workspace operation changed during refresh")
        return
      }
      this.pruneStatusFailures(workspaces)
      const listChanged = this.deps.state.updateWorkspaces(workspaces)
      const changed = this.applyStreamedStatuses() || listChanged
      const recovered = this.workspaceLoadError !== undefined
      this.workspaceLoadError = undefined
      if (changed || recovered) {
        this.broadcastWorkspaces()
      }
    } catch (error) {
      // Polling is best-effort, but retain diagnostics so a broken CLI or
      // daemon cannot make the desktop appear empty without explanation.
      mainLog.warn("[watcher] workspace poll failed", error)
      const message = loadErrorMessage(error)
      if (message !== this.workspaceLoadError) {
        this.workspaceLoadError = message
        this.broadcastWorkspaces()
      }
      if (strict) throw error
    }
  }

  private pruneStatusFailures(workspaces: Workspace[]): void {
    const listed = new Set(workspaces.map(workspaceKey))
    for (const id of this.statusFailures.keys()) {
      if (!listed.has(id)) this.statusFailures.delete(id)
    }
  }

  /**
   * Push the workspace list plus in-flight job state. Sent on one channel so
   * the two can't arrive out of order and show a deleted-but-still-listed
   * workspace as idle between the delete finishing and the list catching up.
   */
  broadcastWorkspaces(): void {
    this.send("workspaces-changed", this.workspaceSnapshot())
  }

  workspaceSnapshot(): WorkspaceSnapshot {
    return {
      revision: ++this.workspaceRevision,
      workspaces: this.deps.state.workspaceList(),
      jobs: this.deps.workspaceJobs.snapshot(),
      loadError: this.workspaceLoadError,
    }
  }

  /** Re-read provider state from disk now, without waiting for the next scheduled poll. */
  async refreshProviders(): Promise<void> {
    await this.queueProviderPoll()
  }

  private queueProviderPoll(): Promise<void> {
    const run = this.providerPollChain.then(() => this.pollProviders())
    this.providerPollChain = run
    return run
  }

  private async pollProviders(): Promise<void> {
    this.providerPolledAt = Date.now()
    const readRevision = this.deps.state.providerReadRevision()
    try {
      // Provider settings are written through the CLI; the daemon's provider
      // list cache may lag that successful write.
      const raw = await this.deps.cli.run<Record<string, ProviderEntry>>([
        "provider",
        "list",
      ])
      const providers = parseProviderEntries(raw)
      const changed = this.deps.state.updateProviders(providers, readRevision)
      const recovered = this.providerLoadError !== undefined
      this.providerLoadError = undefined
      if (changed || recovered) {
        this.broadcastProviders()
      }
    } catch (error) {
      mainLog.warn("[watcher] provider poll failed", error)
      this.providerLoadError = loadErrorMessage(error)
      this.broadcastProviders()
    }
  }

  /**
   * Push the provider list plus in-flight job state. Sent on one channel so
   * the two can't arrive out of order and render a provider as idle-and-
   * uninitialized between an install finishing and its job clearing.
   */
  broadcastProviders(): void {
    this.send("providers-changed", {
      providers: this.deps.state.providerList(),
      jobs: this.deps.providerJobs.snapshot(),
      loadError: this.providerLoadError,
    })
  }

  private async pollMachines(): Promise<void> {
    const daemon = this.deps.daemon
    try {
      const machines = await this.queryWithFallback(
        daemon ? () => daemon.listMachines<Machine[]>() : undefined,
        () => this.deps.cli.run<Machine[]>(["machine", "list"]),
      )
      const changed = this.deps.state.updateMachines(machines)
      const recovered = this.machineLoadError !== undefined
      this.machineLoadError = undefined
      if (changed || recovered) this.broadcastMachines()
    } catch (error) {
      mainLog.warn("[watcher] machine poll failed", error)
      this.machineLoadError = loadErrorMessage(error)
      this.broadcastMachines()
    }
  }

  private broadcastMachines(): void {
    this.send("machines-changed", {
      machines: this.deps.state.machineList(),
      loadError: this.machineLoadError,
    })
  }

  private async pollContexts(): Promise<void> {
    const daemon = this.deps.daemon
    try {
      const entries = await this.queryWithFallback(
        daemon ? () => daemon.listContexts<ContextEntry[]>() : undefined,
        () => this.deps.cli.run<ContextEntry[]>(["context", "list"]),
      )
      const active = entries.find((e) => e.default)?.name ?? ""
      const contexts = entries.map((e) => ({ name: e.name }))
      const previous = this.deps.state.currentContext()
      const changed = this.deps.state.updateContexts(contexts, active)
      const context = this.deps.state.currentContext()
      this.deps.agentTasks?.setContext(context)
      if (previous && previous !== context) this.stream?.restart()
      const recovered = this.contextLoadError !== undefined
      this.contextLoadError = undefined
      if (changed || recovered) this.broadcastContexts()
    } catch (error) {
      mainLog.warn("[watcher] context poll failed", error)
      this.contextLoadError = loadErrorMessage(error)
      this.broadcastContexts()
    }
  }

  private broadcastContexts(): void {
    this.send("contexts-changed", {
      ...this.deps.state.contextList(),
      loadError: this.contextLoadError,
    })
  }

  private send(channel: string, payload: unknown): void {
    sendRendererEvent(this.deps.getMainWindow, channel, payload)
  }
}
