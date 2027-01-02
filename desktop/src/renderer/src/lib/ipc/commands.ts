import type {
  AuditEntry,
  Context,
  EnvVar,
  LoadCatalogResult,
  LogEntry,
  Machine,
  MachineProfile,
  OnExpiry,
  OptionValue,
  Provider,
  ProviderOption,
  ProviderVersion,
  ProviderVersionCheckResult,
  Secret,
  SecretProtectionActionInput,
  SecretProtectionActionResult,
  SecretProtectionStatus,
  SshKeyInfo,
  Workspace,
} from "$lib/types/index.js"
import type {
  AgentTaskList,
  AgentTaskReview,
  AgentTaskStartRequest,
} from "$shared/agent-tasks.js"
import type { AppNavigationAcknowledgment } from "$shared/app-route.js"
import type {
  CompareCheckRequest,
  CompareCheckResult,
  CompareMatrixRequest,
  CompareMatrixResult,
  ComparePlan,
  CompareStartRequest,
  Comparison,
} from "$shared/compare.js"
import type { ExpiryChoice, ExpiryPrompt } from "$shared/expiry.js"
import type {
  LinuxDesktopIntegrationResult,
  LinuxDesktopIntegrationStatus,
} from "$shared/linux-desktop-integration.js"
import type { MachineDiagnosticsCache } from "$shared/machine-diagnostics-types.js"
import type { PoolList } from "$shared/pools.js"
import type {
  ProviderIconReply,
  ProviderIconRequest,
} from "$shared/provider-icon.js"
import type { StartupPlan, StartupPlanRequest } from "$shared/startup-plan.js"
import type {
  LatestRunHooks,
  LogIndexResponse,
  LogReadResponse,
  LogRunExportRequest,
  LogRunExportResult,
  LogRunReadRequest,
  LogRunsRequest,
} from "$shared/workspace-logs.js"
import type {
  WorkspacePresentationErrorCode,
  WorkspacePresentationFailure,
  WorkspacePresentationField,
  WorkspacePresentationReply,
  WorkspacePresentationRequest,
  WorkspacePresentationResult,
} from "$shared/workspace-presentation.js"
import { invoke } from "./bridge.js"

type CommandEnvelope =
  | { ok: true }
  | {
      ok: false
      message: string
      cliError?: import("$shared/cli-error.js").CLIError
    }

/** Unwrap a structured command envelope, rethrowing failures as an Error with .cliError attached. */
function unwrapEnvelope(result: CommandEnvelope): void {
  if (result.ok) return
  const err = new Error(result.message) as Error & {
    cliError?: import("$shared/cli-error.js").CLIError
  }
  if (result.cliError) err.cliError = result.cliError
  throw err
}

export function workspaceStartupPlan(
  request: StartupPlanRequest,
): Promise<StartupPlan> {
  return invoke("workspace_startup_plan", { ...request })
}

// Workspace commands
export async function workspaceList(): Promise<Workspace[]> {
  return invoke<Workspace[]>("workspace_list")
}

export interface WorkspaceSnapshot {
  revision: number
  workspaces: Workspace[]
  jobs: Record<string, import("$shared/workspace-operation.js").WorkspaceJob>
  loadError?: string
}
export function workspaceSnapshot(): Promise<WorkspaceSnapshot> {
  return invoke<WorkspaceSnapshot>("workspace_snapshot")
}
export function workspaceRefresh(workspaceId: string): Promise<void> {
  return invoke<void>("workspace_refresh", { workspaceId })
}

export async function workspaceUp(params: {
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
  onExpiry?: OnExpiry
  recovery?: boolean
  commandId?: string
}): Promise<string> {
  return invoke<string>("workspace_up", params)
}

export async function workspaceStop(
  workspaceId: string,
  commandId?: string,
): Promise<string> {
  return invoke<string>("workspace_stop", { workspaceId, commandId })
}

export async function workspaceDelete(
  workspaceId: string,
  commandId?: string,
): Promise<string> {
  return invoke<string>("workspace_delete", { workspaceId, commandId })
}

export async function workspaceRebuild(
  workspaceId: string,
  commandId?: string,
): Promise<string> {
  return invoke<string>("workspace_rebuild", { workspaceId, commandId })
}

export async function workspaceReset(
  workspaceId: string,
  commandId?: string,
): Promise<string> {
  return invoke<string>("workspace_reset", { workspaceId, commandId })
}

export async function workspaceStatus(
  workspaceId: string,
  recovery = false,
): Promise<string> {
  return invoke<string>("workspace_status", { workspaceId, recovery })
}

export async function workspaceDesktopOpen(workspaceId: string): Promise<void> {
  return invoke("workspace_desktop_open", { workspaceId })
}

export async function workspaceRename(
  workspaceId: string,
  newWorkspaceId: string,
): Promise<void> {
  return invoke("workspace_rename", { workspaceId, newWorkspaceId })
}

export class WorkspaceEditError extends Error {
  readonly field: WorkspacePresentationField
  readonly code: WorkspacePresentationErrorCode
  readonly conflict?: string

  constructor(failure: WorkspacePresentationFailure) {
    super(failure.message)
    this.name = "WorkspaceEditError"
    this.field = failure.field
    this.code = failure.code
    this.conflict = failure.conflict
  }
}

export async function workspaceEdit(
  request: WorkspacePresentationRequest,
): Promise<WorkspacePresentationResult> {
  const reply = await invoke<WorkspacePresentationReply>("workspace_edit", {
    ...request,
  })
  if (!reply.ok) throw new WorkspaceEditError(reply)
  return reply.result
}

export async function workspaceSetIde(
  workspaceId: string,
  ide: string,
): Promise<void> {
  return invoke("workspace_set_ide", { workspaceId, ide })
}

export async function openDirectoryDialog(): Promise<string | null> {
  return invoke<string | null>("dialog_open_directory")
}

// Provider commands
export async function providerList(): Promise<Provider[]> {
  return invoke<Provider[]>("provider_list")
}

export async function providerIcon(
  request: ProviderIconRequest,
): Promise<ProviderIconReply> {
  return invoke<ProviderIconReply>("provider_icon", { ...request })
}

export async function providerAdd(
  name: string,
  source?: string,
  singleMachine?: boolean,
): Promise<void> {
  return invoke("provider_add", { name, source, singleMachine })
}

export async function providerSetSingleMachine(
  name: string,
  enabled: boolean,
): Promise<void> {
  return invoke("provider_set_single_machine", { name, enabled })
}

export async function providerDelete(name: string): Promise<void> {
  return invoke("provider_delete", { name })
}

export async function providerUse(name: string): Promise<void> {
  return invoke("provider_use", { name })
}

export async function providerInit(name: string): Promise<void> {
  unwrapEnvelope(await invoke<CommandEnvelope>("provider_init", { name }))
}

export async function providerInitStreaming(name: string): Promise<string> {
  return invoke<string>("provider_init_streaming", { name })
}

/**
 * Release a provider job the caller opened but will not finish, e.g. when the
 * user skips initialization or abandons the add wizard after the install.
 */
export async function providerReleaseJob(name: string): Promise<void> {
  return invoke<void>("provider_release_job", { name })
}

export async function providerUpdateStreaming(
  name: string,
  tag?: string,
): Promise<string> {
  return invoke<string>("provider_update_streaming", { name, tag })
}

export async function providerRefreshState(name: string): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("provider_refresh_state", { name }),
  )
}

export async function providerOptions(
  name: string,
): Promise<Record<string, ProviderOption>> {
  return invoke<Record<string, ProviderOption>>("provider_options", { name })
}

export async function providerProfiles(
  name: string,
): Promise<MachineProfile[]> {
  return (
    (await invoke<MachineProfile[] | null>("provider_profiles", { name })) ?? []
  )
}

export async function expiryPrompts(): Promise<ExpiryPrompt[]> {
  return invoke<ExpiryPrompt[]>("expiry_prompts")
}

export async function expiryResolve(
  workspaceId: string,
  choice: ExpiryChoice,
): Promise<void> {
  return invoke("expiry_resolve", { workspaceId, choice })
}

export async function providerAvailable(): Promise<string[]> {
  return invoke<string[]>("provider_available")
}

export async function providerSetOptions(
  name: string,
  options: Record<string, OptionValue>,
  singleMachine?: boolean,
): Promise<void> {
  const optionArgs = Object.entries(options).map(
    ([key, val]) => `${key}=${val}`,
  )
  return invoke("provider_set_options", {
    name,
    options: optionArgs,
    ...(singleMachine === undefined ? {} : { singleMachine }),
  })
}

export async function providerRename(
  name: string,
  newName: string,
): Promise<void> {
  return invoke("provider_rename", { name, newName })
}

export async function providerListVersions(name: string, noCache?: boolean) {
  return invoke<{
    versions: ProviderVersion[]
    unsupported: boolean
    error?: string
  }>("provider_list_versions", { name, noCache })
}

export async function providerSetVersion(
  name: string,
  tag: string,
): Promise<void> {
  return invoke("provider_set_version", { name, tag })
}

export async function providerCheckUpdates() {
  return invoke<Record<string, ProviderVersionCheckResult>>(
    "provider_check_updates",
  )
}

export async function providerGetUpdateCache() {
  return invoke<{
    updates: Record<string, ProviderVersionCheckResult>
    lastCheckedAt: string | null
  }>("provider_get_update_cache")
}

// Image catalog commands
export async function imageCatalogGet(): Promise<LoadCatalogResult> {
  return invoke<LoadCatalogResult>("image_catalog_get")
}

export async function imageCatalogRefresh(): Promise<LoadCatalogResult> {
  return invoke<LoadCatalogResult>("image_catalog_refresh")
}

/** Host container platform as `os/arch` (e.g. "linux/arm64"). */
export async function getHostPlatform(): Promise<string> {
  return invoke<string>("get_host_platform")
}

/** Supported `os/arch` platforms for an image ref, via the registry manifest. */
export async function getImagePlatforms(ref: string): Promise<string[]> {
  return invoke<string[]>("image_inspect_platforms", { ref })
}

export async function stateReload(): Promise<void> {
  return invoke("state_reload")
}

export async function logsOpen(): Promise<void> {
  return invoke("logs_open")
}

// Machine commands
export async function machineList(): Promise<Machine[]> {
  return invoke<Machine[]>("machine_list")
}

export async function machineCreate(
  name: string,
  provider: string,
  options?: Record<string, OptionValue>,
): Promise<void> {
  return invoke("machine_create", { name, provider, options })
}

export async function machineDelete(
  id: string,
  force?: boolean,
): Promise<void> {
  return invoke("machine_delete", { id, force: force ?? false })
}

export async function machineStart(id: string): Promise<void> {
  return invoke("machine_start", { id })
}

export async function machineStop(id: string): Promise<void> {
  return invoke("machine_stop", { id })
}

export async function machineStatus(id: string): Promise<string> {
  const raw = await invoke<string>("machine_status", { id })
  try {
    const parsed = JSON.parse(raw) as { state?: string }
    return parsed.state ?? ""
  } catch {
    return raw.trim()
  }
}

export async function machineDiagnosticsGet(
  id: string,
): Promise<MachineDiagnosticsCache | null> {
  return invoke<MachineDiagnosticsCache | null>("machine_diagnostics_get", {
    id,
  })
}

export async function machineDiagnosticsRefresh(
  id: string,
): Promise<MachineDiagnosticsCache> {
  return invoke<MachineDiagnosticsCache>("machine_diagnostics_refresh", { id })
}

// Context commands
export async function contextList(): Promise<{
  contexts: Context[]
  activeContext: string
}> {
  return invoke("context_list")
}

export async function contextUse(name: string): Promise<void> {
  return invoke("context_use", { name })
}

export async function contextOptions(
  context?: string,
): Promise<Record<string, { value?: string }>> {
  return invoke("context_options", { context })
}

export async function contextSetOptions(
  options: string[],
  context?: string,
): Promise<void> {
  return invoke("context_set_options", { options, context })
}

export async function contextCreate(name: string): Promise<void> {
  return invoke("context_create", { name })
}

export async function contextDelete(name: string): Promise<void> {
  return invoke("context_delete", { name })
}

export async function secretProtectionStatus(): Promise<SecretProtectionStatus> {
  const result = await invoke<SecretProtectionStatus | CommandEnvelope>(
    "secret_protection_status",
  )
  if ("ok" in result) {
    unwrapEnvelope(result)
    throw new Error("Unable to load secret security status.")
  }
  return result
}

export function secretProtectionAction(
  input: SecretProtectionActionInput,
): Promise<SecretProtectionActionResult> {
  return invoke<SecretProtectionActionResult>("secret_protection_action", {
    ...input,
  })
}

export function secretUnlockRequest(): Promise<SecretProtectionActionResult> {
  return invoke<SecretProtectionActionResult>("secret_unlock_request")
}

export async function secretSessionClear(): Promise<void> {
  const result = await invoke<undefined | CommandEnvelope>(
    "secret_session_clear",
  )
  if (result) unwrapEnvelope(result)
}

export async function secretList(): Promise<Secret[]> {
  return invoke<Secret[]>("secret_list")
}

export async function secretSet(
  name: string,
  value: string,
  context?: string,
): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("secret_set", {
      name,
      value,
      ...(context === undefined ? {} : { context }),
    }),
  )
}

export async function secretDelete(
  name: string,
  context?: string,
): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("secret_delete", {
      name,
      ...(context === undefined ? {} : { context }),
    }),
  )
}

export async function secretAttach(
  name: string,
  context: string,
): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("secret_attach", { name, context }),
  )
}

export async function secretDetach(
  name: string,
  context: string,
): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("secret_detach", { name, context }),
  )
}

export async function envList(context?: string): Promise<EnvVar[]> {
  return context === undefined
    ? invoke<EnvVar[]>("env_list")
    : invoke<EnvVar[]>("env_list", { context })
}

export async function envSet(
  name: string,
  value: string,
  context?: string,
): Promise<void> {
  unwrapEnvelope(
    await invoke<CommandEnvelope>("env_set", {
      name,
      value,
      ...(context === undefined ? {} : { context }),
    }),
  )
}

export async function envDelete(name: string, context: string): Promise<void> {
  unwrapEnvelope(await invoke<CommandEnvelope>("env_delete", { name, context }))
}

export async function envAttach(name: string, context: string): Promise<void> {
  unwrapEnvelope(await invoke<CommandEnvelope>("env_attach", { name, context }))
}

export async function envDetach(name: string, context: string): Promise<void> {
  unwrapEnvelope(await invoke<CommandEnvelope>("env_detach", { name, context }))
}

// Audit commands
export async function auditRecent(limit?: number): Promise<AuditEntry[]> {
  return invoke<AuditEntry[]>("audit_recent", { limit })
}

export async function auditByResource(
  resourceType: string,
  resourceId: string,
  limit?: number,
): Promise<AuditEntry[]> {
  return invoke<AuditEntry[]>("audit_by_resource", {
    resourceType,
    resourceId,
    limit,
  })
}

// App lifecycle
export async function appReady(): Promise<void> {
  return invoke<void>("app_ready")
}

export function appNavigationApplied(
  request: AppNavigationAcknowledgment,
): Promise<void> {
  return invoke<void>("app_navigation_applied", { ...request })
}

// System commands
export async function devsyVersion(): Promise<string> {
  return invoke<string>("devsy_version")
}

export async function devsyUpgrade(version: string): Promise<string> {
  return invoke<string>("devsy_upgrade", { version })
}

export async function devsyUpgradeDryRun(version: string): Promise<string> {
  return invoke<string>("devsy_upgrade_dry_run", { version })
}

// Log commands
export async function workspaceLogsList(
  workspaceId: string,
): Promise<LogEntry[]> {
  return invoke<LogEntry[]>("workspace_logs_list", { workspaceId })
}

export async function workspaceLogRead(
  workspaceId: string,
  filename: string,
): Promise<string> {
  return invoke<string>("workspace_log_read", { workspaceId, filename })
}

export async function workspaceLogDelete(
  workspaceId: string,
  filename: string,
): Promise<void> {
  return invoke<void>("workspace_log_delete", { workspaceId, filename })
}

// Retained build and lifecycle history. A null result means the request was
// superseded or cancelled and must be ignored.
export async function workspaceLogRuns(
  request: LogRunsRequest,
): Promise<LogIndexResponse | null> {
  return invoke<LogIndexResponse | null>("workspace_log_runs", { ...request })
}

export async function workspaceLogLatestHooks(
  request: LogRunsRequest,
): Promise<LatestRunHooks | null> {
  return invoke<LatestRunHooks | null>("workspace_log_latest_hooks", {
    ...request,
  })
}

export async function workspaceLogRunRead(
  request: LogRunReadRequest,
): Promise<LogReadResponse | null> {
  return invoke<LogReadResponse | null>("workspace_log_run_read", {
    ...request,
  })
}

/** Cancels only history readers, never the workspace task follower. */
export async function workspaceLogRunCancel(): Promise<void> {
  return invoke<void>("workspace_log_run_cancel")
}

export async function workspaceLogRunExport(
  request: LogRunExportRequest,
): Promise<LogRunExportResult> {
  return invoke<LogRunExportResult>("workspace_log_run_export", {
    ...request,
  })
}

// SSH key commands
export async function sshKeyList(): Promise<SshKeyInfo[]> {
  return invoke<SshKeyInfo[]>("ssh_key_list")
}

export async function sshKeyGenerate(params: {
  name: string
  keyType?: string
  comment?: string
}): Promise<SshKeyInfo> {
  return invoke<SshKeyInfo>("ssh_key_generate", params)
}

// Release channel
export type ReleaseChannel = "stable" | "beta"

export async function getReleaseChannel(): Promise<ReleaseChannel> {
  return invoke<ReleaseChannel>("get_release_channel")
}

export async function setReleaseChannel(
  channel: ReleaseChannel,
): Promise<void> {
  return invoke("set_release_channel", { channel })
}

export async function checkForUpdates(): Promise<void> {
  return invoke("check_for_updates")
}

export async function installUpdate(): Promise<void> {
  return invoke("install_update")
}

export async function downloadUpdate(): Promise<void> {
  return invoke("download_update")
}

export async function getAppVersion(): Promise<string> {
  return invoke<string>("get_app_version")
}

export async function getAutoDownload(): Promise<boolean> {
  return invoke<boolean>("get_auto_download")
}

export async function setAutoDownload(enabled: boolean): Promise<void> {
  return invoke("set_auto_download", { enabled })
}

// Analytics
export async function usageDataBlockedBy(): Promise<
  "environment" | "context" | null
> {
  return invoke<"environment" | "context" | null>("usage_data_blocked_by")
}

export function analyticsTrack(
  name: string,
  properties?: Record<string, unknown>,
): void {
  invoke("analytics_track", { name, properties }).catch(() => {})
}

export async function getAppSettings(): Promise<
  import("$shared/app-settings.js").AppSettingsState
> {
  return invoke<import("$shared/app-settings.js").AppSettingsState>(
    "get_app_settings",
  )
}

export async function setAppSettings(
  patch: Partial<import("$shared/app-settings.js").AppSettings>,
): Promise<import("$shared/app-settings.js").AppSettingsState> {
  return invoke<import("$shared/app-settings.js").AppSettingsState>(
    "set_app_settings",
    { patch },
  )
}

export async function getLinuxDesktopIntegration(): Promise<LinuxDesktopIntegrationStatus> {
  return invoke<LinuxDesktopIntegrationStatus>("get_linux_desktop_integration")
}

export async function installLinuxDesktopIntegration(): Promise<LinuxDesktopIntegrationResult> {
  return invoke<LinuxDesktopIntegrationResult>(
    "install_linux_desktop_integration",
  )
}

export async function removeLinuxDesktopIntegration(): Promise<LinuxDesktopIntegrationResult> {
  return invoke<LinuxDesktopIntegrationResult>(
    "remove_linux_desktop_integration",
  )
}

export async function compareList(): Promise<Comparison[]> {
  return invoke<Comparison[]>("compare_list")
}

export async function compareStatus(name: string): Promise<Comparison> {
  return invoke<Comparison>("compare_status", { name })
}

export async function compareDiff(
  name: string,
  candidate: string,
  other?: string,
  tree?: string,
): Promise<string> {
  return invoke<string>("compare_diff", { name, candidate, other, tree })
}

export async function compareCheck(
  request: CompareCheckRequest,
): Promise<CompareCheckResult> {
  return invoke<CompareCheckResult>("compare_check", { ...request })
}

export async function compareMatrix(
  request: CompareMatrixRequest,
): Promise<CompareMatrixResult> {
  return invoke<CompareMatrixResult>("compare_matrix", { ...request })
}

export async function compareLog(name: string): Promise<string> {
  return invoke<string>("compare_log", { name })
}

export async function comparePlan(
  request: CompareStartRequest,
): Promise<ComparePlan> {
  return invoke<ComparePlan>("compare_plan", { ...request })
}

export async function compareStart(
  request: CompareStartRequest,
): Promise<void> {
  return invoke<void>("compare_start", { ...request })
}

export async function compareResume(
  name: string,
  retryFailed = false,
): Promise<void> {
  return invoke<void>("compare_resume", { name, retryFailed })
}

export async function compareKeep(
  name: string,
  candidate: string,
  tree: string,
): Promise<void> {
  return invoke<void>("compare_keep", { name, candidate, tree })
}

export async function compareAnswer(
  name: string,
  candidate: string,
  text: string,
): Promise<void> {
  return invoke<void>("compare_answer", { name, candidate, text })
}

export async function compareCancel(name: string): Promise<void> {
  return invoke<void>("compare_cancel", { name })
}

export async function compareDelete(
  name: string,
  force = false,
): Promise<void> {
  return invoke<void>("compare_delete", { name, force })
}

export async function comparePickRepository(): Promise<string | undefined> {
  return invoke<string | undefined>("compare_pick_repository")
}

export async function agentTaskList(): Promise<AgentTaskList> {
  return invoke<AgentTaskList>("agent_task_list")
}

export async function agentTaskRefresh(): Promise<void> {
  return invoke<void>("agent_task_refresh")
}

export async function agentTaskStart(
  request: AgentTaskStartRequest,
): Promise<void> {
  return invoke<void>("agent_task_start", { ...request })
}

export async function agentTaskAnswer(
  workspace: string,
  name: string,
  text: string,
  questionId?: string,
): Promise<void> {
  return invoke<void>("agent_task_answer", {
    workspace,
    name,
    text,
    questionId,
  })
}

export async function agentTaskResume(
  workspace: string,
  name: string,
): Promise<void> {
  return invoke<void>("agent_task_resume", { workspace, name })
}

export async function agentTaskStop(
  workspace: string,
  name: string,
): Promise<void> {
  return invoke<void>("agent_task_stop", { workspace, name })
}

export async function agentTaskDiscard(
  workspace: string,
  name: string,
  reviewId: string,
): Promise<void> {
  return invoke<void>("agent_task_discard", { workspace, name, reviewId })
}

export async function agentTaskKeep(
  workspace: string,
  name: string,
  reviewId: string,
): Promise<void> {
  return invoke<void>("agent_task_keep", { workspace, name, reviewId })
}

export async function agentTaskReview(
  workspace: string,
  name: string,
): Promise<AgentTaskReview> {
  return invoke("agent_task_review", { workspace, name })
}

export async function agentTaskOutput(
  workspace: string,
  name: string,
): Promise<string> {
  return invoke<string>("agent_task_output", { workspace, name })
}

export async function workspaceExtend(
  workspaceId: string,
  hours: number,
): Promise<void> {
  return invoke<void>("workspace_extend", { workspaceId, hours })
}

export function poolSessions(pool: string): Promise<PoolList> {
  return invoke<PoolList>("pool_list", { pool })
}

export async function wslSupported(): Promise<boolean> {
  return invoke<boolean>("wsl_supported")
}

export async function wslWorkspacesList(): Promise<
  import("$shared/wsl.js").WslSnapshot
> {
  return invoke<import("$shared/wsl.js").WslSnapshot>("wsl_workspaces_list")
}

export async function addressesHttpsStatus(): Promise<boolean> {
  return invoke<boolean>("addresses_https_status")
}

export async function addressesHttpsSet(enabled: boolean): Promise<void> {
  return invoke<void>("addresses_https_set", { enabled })
}
