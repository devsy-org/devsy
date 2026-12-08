/**
 * Request and response types for the Remote access (gateway) IPC. Shapes
 * mirror `devsy gateway ... --result-format=json`; the CLI stays authoritative.
 * Nothing here carries a private key or a control socket path.
 */

/** One SSH public key line. The adapter and the browser mock share it. */
export const PUBLIC_KEY_LINE =
  /^[a-z][a-z0-9@.-]* [A-Za-z0-9+/]{20,}={0,3}( [^\r\n]*)?$/u

/** What the worker reports. "disabled" is derived: saved choice off, no worker. */
export type GatewayWorkerState =
  | "disabled"
  | "starting"
  | "listening"
  | "bind-failed"
  | "stopped"
  | "unreachable"

export interface GatewayEndpointView {
  gatewayId: string
  enabled: boolean
  listenAddress: string
  advertisedHost: string
  remoteReachable: boolean
  generation: number
}

export interface GatewayWorkerView {
  state: GatewayWorkerState
  listenAddress?: string
  appliedGeneration: number
  startedAt?: string
  error?: string
}

export interface GatewayStatus {
  configured: boolean
  gateway?: GatewayEndpointView
  worker: GatewayWorkerView
  /** SHA256 fingerprint of the gateway host key, when one exists. */
  hostKeyFingerprint?: string
}

export type GatewayGrantState =
  | "active"
  | "revoked"
  | "disabled"
  | "workspace-disabled"
  | "gateway-disabled"

export interface GatewayGrant {
  id: string
  label: string
  context: string
  workspaceId: string
  workspaceUid: string
  user: string
  uid: number
  gid: number
  fingerprint: string
  state: GatewayGrantState
  createdAt: string
}

export interface GatewayWorkspaceAccess {
  context: string
  workspaceUid: string
  enabled: boolean
}

export interface GatewayList {
  gateway: GatewayEndpointView
  grants: GatewayGrant[]
  workspaces: GatewayWorkspaceAccess[]
}

export interface GatewayConnection {
  id: string
  grantId: string
  context: string
  workspaceUid: string
  fingerprint: string
  remoteAddress: string
  startedAt: string
  phase: "connecting" | "connected" | string
}

export interface GatewayClientConfig {
  grantId: string
  host: string
  port: string
  user: string
  hostKeyAlias: string
  hostKeyLine: string
  hostKeyFingerprint: string
  clientKeyFingerprint: string
  sshConfig: string
  knownHostsLine: string
  note?: string
}

/** Identifies one workspace the way the CLI does. UID is the authorization key. */
export interface GatewayWorkspaceRef {
  workspaceId: string
  context: string
  expectedUid: string
}

export interface GatewayConfigureRequest {
  /** IP:port. Omit to leave unchanged. */
  listen?: string
  /** Host name or IP clients connect to. Omit to leave unchanged. */
  advertiseHost?: string
}

/** Public key source: pasted text, or a path chosen by the main-process picker. */
export type GatewayKeySource =
  | { kind: "text"; text: string }
  | { kind: "file"; pickToken: string }

export interface GatewayGrantRequest extends GatewayWorkspaceRef {
  label: string
  key: GatewayKeySource
  /** Fixed non-root container user. Omit to use the workspace default. */
  user?: string
}

export interface GatewayWorkspaceAccessRequest extends GatewayWorkspaceRef {
  enabled: boolean
}

export interface GatewayRevokeRequest {
  grantId: string
}

export interface GatewayDisconnectRequest {
  connectionId: string
}

export interface GatewayConfigRequest {
  grantId: string
}

/** A file picked in the main process. The path never reaches the renderer. */
export interface GatewayKeyPick {
  pickToken: string
  /** Base name only, for display. */
  fileName: string
}

export type GatewayErrorCode =
  | "untrusted-sender"
  | "invalid-request"
  | "cancelled"
  | "cli-failed"

export interface GatewayFailure {
  ok: false
  code: GatewayErrorCode
  message: string
  /** Set when the failure belongs to one grant, so the form can show it inline. */
  grantSpecific?: boolean
}

export type GatewayReply<T> = { ok: true; value: T } | GatewayFailure

export const GATEWAY_CHANNELS = {
  status: "gateway_status",
  list: "gateway_list",
  configure: "gateway_configure",
  start: "gateway_start",
  stop: "gateway_stop",
  grant: "gateway_grant",
  setWorkspaceAccess: "gateway_set_workspace_access",
  revoke: "gateway_revoke",
  config: "gateway_config",
  sessions: "gateway_sessions",
  disconnect: "gateway_disconnect",
  pickPublicKey: "gateway_pick_public_key",
} as const
