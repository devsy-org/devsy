// Types matching the Rust daemon types (camelCase)

export interface WorkspaceSource {
  gitRepository?: string
  gitBranch?: string
  gitCommit?: string
  localFolder?: string
  image?: string
  container?: string
  snapshot?: string
}

export interface WorkspaceIDEConfig {
  name?: string
  options?: Record<string, OptionValue>
}

export interface WorkspaceMachineConfig {
  id?: string
  autoDelete?: boolean
}

export interface WorkspaceProviderConfig {
  name?: string
  options?: Record<string, OptionValue>
}

export interface WorkspacePlatformMetadata {
  instanceName?: string
  project?: string
  displayName?: string
}

export interface Workspace {
  id: string
  uid?: string
  picture?: string
  provider?: WorkspaceProviderConfig
  machine?: WorkspaceMachineConfig
  ide?: WorkspaceIDEConfig
  source?: WorkspaceSource
  creationTimestamp?: string
  lastUsed?: string
  expiresAt?: string
  onExpiry?: OnExpiry
  imported?: boolean
  setupFailure?: import("$shared/workspace-logs.js").LatestHookFailure
  devContainerFeatures?: string
  context?: string
  status?: string
  statusError?: string
  displayName?: string
  effectiveDisplayName?: string
  sshHostAlias?: string
  preferredSSHHost?: string
  canonicalSSHHost?: string
  pro?: WorkspacePlatformMetadata
}

export type OptionValue = string | number | boolean

export interface ProviderOptionEnum {
  value?: string
  displayName?: string
}

export type ProviderOptionEnumValue = string | ProviderOptionEnum

export interface ProviderSource {
  github?: string
  file?: string
  url?: string
  raw?: string
  previousRef?: string
}

export interface ProviderOptionGroup {
  name?: string
  options?: string[]
  defaultVisible?: boolean
}

export interface ProviderOption {
  name: string
  displayName?: string
  description?: string
  default?: OptionValue
  value?: OptionValue
  enum?: ProviderOptionEnumValue[]
  required?: boolean
  hidden?: boolean
  password?: boolean
  command?: string
  type?: string
  group?: string
}

export type ProviderStatus =
  | "not_initialized"
  | "initializing"
  | "initialized"
  | "failed"

export interface Provider {
  name: string
  version?: string
  source?: ProviderSource
  /** Manifest-authored light icon reference; never rendered directly. */
  icon?: string
  /** Manifest-authored dark icon reference; never rendered directly. */
  iconDark?: string
  /** Selects the immutable cached icon revision; changes on asset/source update. */
  iconRevision?: string
  description?: string
  options?: Record<string, ProviderOption>
  optionGroups?: ProviderOptionGroup[]
  isDefault?: boolean
  deprecated?: boolean
  needsDevsy?: string
  status?: ProviderStatus
  state?: {
    initialized?: boolean
    singleMachine?: boolean
  }
}

export interface MachineProfile {
  name: string
  origin: string
  description?: string
  options?: Record<string, string>
}

export type OnExpiry = "stop" | "delete"

/**
 * In-flight provider work, tracked by the main process. Distinct from
 * `Provider.state.initialized`, which records whether the provider on disk
 * has run its init - false both for "never initialized" and "installing now".
 */
export interface ProviderJob {
  activity: "installing" | "initializing" | "updating"
  phase?: string
  state?: "started" | "succeeded" | "failed" | "skipped"
  operationId?: string
  parentOperationId?: string
  durationMs?: number
  error?: string
  errorCode?: string
  errorHint?: string
  errorContext?: Record<string, string>
  logs?: string[]
}

export type { WorkspaceJob } from "$shared/workspace-operation.js"

export interface ProviderVersion {
  tag: string
  publishedAt: string
  prerelease: boolean
  current: boolean
  requires?: string
  compatible?: boolean
}

export interface ProviderVersionCheckResult {
  current: string
  latest: string
  updateAvailable: boolean
  unsupported: boolean
  error?: string
  blocked?: string
  blockedRequires?: string
}

export type {
  CatalogAgent,
  CatalogCategory,
  CatalogImage,
  CatalogOrigin,
  ImageCatalog,
  LoadCatalogResult,
} from "$shared/image-catalog-types.js"

export interface MachineProviderConfig {
  name?: string
}

export interface Machine {
  id: string
  provider?: MachineProviderConfig
  status?: string
  creationTimestamp?: string
  lastUsed?: string
}

export interface Context {
  name: string
  options?: Record<string, OptionValue>
}

export type SecretAvailability =
  | "available"
  | "locked"
  | "missing"
  | "backend_unavailable"
  | "unknown"

export interface SecretProtectionFileEntry {
  name: string
  context: string
  backend?: "file"
}

export interface SecretProtectionStatus {
  availability: SecretAvailability
  reasonCode?: string
  /** Exact Go file-key source values; keyring/file are automatic modes. */
  keySource: "" | "passphrase" | "keyring" | "file"
  remembered: boolean
  rememberedAvailable: boolean
  fileEntries: SecretProtectionFileEntry[]
  sessionUnlocked: boolean
}

export type SecretProtectionAction =
  | "set-passphrase"
  | "change-passphrase"
  | "remove-passphrase"
  | "remember"
  | "forget"

export interface SecretProtectionActionInput {
  action: SecretProtectionAction
  newPassphrase?: string
  currentPassphrase?: string
}

export interface SecretProtectionActionResult {
  ok: boolean
  message?: string
  cliError?: import("$shared/cli-error.js").CLIError
}

export interface Secret {
  name: string
  context: string
  created?: string
  lastUsed?: string
  orphaned?: boolean
  /** Whether Devsy can currently read this secret's value. */
  availability?: SecretAvailability
  backend?: "keyring" | "file"
  attached?: boolean
}

export interface EnvVar {
  name: string
  value: string
  context: string
  attached: boolean
}

export interface CommandProgress {
  commandId: string
  lines?: string[]
  message?: string
  /** Optional log level; populated when the underlying stderr line was JSON. */
  level?: "info" | "warn" | "error"
  done: boolean
  /**
   * Whether the command succeeded. Set on the final (done: true) event by the
   * main process, which knows the exit code - consumers should read this
   * rather than pattern-matching the log text.
   */
  success?: boolean
  /**
   * Structured CLI error. Present only on the final (done: true) event when the
   * CLI emitted a `cliError` field on its zap JSON output.
   */
  cliError?: import("$shared/cli-error.js").CLIError
}

/** A workspace phase transition, pushed as it happens. */
export interface WorkspaceStatus {
  commandId: string
  workspaceId: string
  phase: string
  pipeline?: string
  step?: string
  state: "started" | "succeeded" | "failed" | "skipped"
  operationId?: string
  parentOperationId?: string
  durationMs?: number
  error?: {
    code?: string
    message: string
    hint?: string
    context?: Record<string, string>
  }
}

export interface AuditEntry {
  id: number
  timestamp: string
  action: string
  resourceType: string
  resourceId: string
  details: string
  success: boolean
}

export interface LogEntry {
  workspaceId: string
  filename: string
  createdAt: string
  sizeBytes: number
}

export interface SshKeyInfo {
  name: string
  keyType: string
  fingerprint: string
  comment: string
  publicKey: string
  path: string
  hasPassphrase: boolean
}
