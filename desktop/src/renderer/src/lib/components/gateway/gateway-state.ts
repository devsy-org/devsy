import type {
  GatewayConnection,
  GatewayGrant,
  GatewayGrantState,
  GatewayWorkerState,
  GatewayWorkspaceAccess,
  GatewayWorkspaceRef,
} from "$shared/gateway.js"

export interface WorkerPresentation {
  label: string
  variant: "default" | "secondary" | "destructive" | "outline"
  summary: string
}

/** What the badge and sentence say. Only the worker state decides this. */
export const WORKER_PRESENTATION: Record<
  GatewayWorkerState,
  WorkerPresentation
> = {
  disabled: {
    label: "Disabled",
    variant: "outline",
    summary: "Remote access is off. Nothing is listening.",
  },
  starting: {
    label: "Starting",
    variant: "secondary",
    summary: "The worker is starting. It is not accepting connections yet.",
  },
  listening: {
    label: "Listening",
    variant: "default",
    summary: "The worker is accepting connections.",
  },
  "bind-failed": {
    label: "Bind failed",
    variant: "destructive",
    summary: "The worker could not bind the listener address.",
  },
  stopped: {
    label: "Stopped",
    variant: "secondary",
    summary: "The worker is not running. Nothing is listening.",
  },
  unreachable: {
    label: "Unreachable",
    variant: "destructive",
    summary:
      "The worker did not answer. It may still be running, so this page cannot say whether clients can connect.",
  },
}

export const DEFAULT_LISTEN_ADDRESS = "127.0.0.1:22022"
export const PORT_RULE_HINT =
  "Port 1024-65535, not 2222. A port that is already in use is an error: Devsy does not pick another one."

/** Splits "host:port" and "[v6]:port". Returns null when there is no port. */
export function splitHostPort(
  address: string,
): { host: string; port: string } | null {
  const value = address.trim()
  const bracket = /^\[([^\]]+)\]:(\d*)$/.exec(value)
  if (bracket) return { host: bracket[1], port: bracket[2] }
  const at = value.lastIndexOf(":")
  if (at < 0 || value.indexOf(":") !== at) return null
  return { host: value.slice(0, at), port: value.slice(at + 1) }
}

/** Canonical form of a bare IPv6 address (no brackets), or null if invalid. */
function canonicalIPv6(host: string): string | null {
  if (!host.includes(":") || /[\s/[\]%]/.test(host)) return null
  try {
    return new URL(`http://[${host}]/`).hostname.slice(1, -1)
  } catch {
    return null
  }
}

// Matches the CLI, which compares the parsed address. IPv4-mapped forms are
// normalized to hex, so ::ffff:127.0.0.1 arrives as ::ffff:7f00:1.
export function isLoopbackAddress(address: string | undefined): boolean {
  if (!address) return false
  const parts = splitHostPort(address)
  if (!parts) return false
  const host = parts.host.toLowerCase()
  if (host === "localhost" || /^127\./.test(host)) return true
  const v6 = canonicalIPv6(host)
  return (
    v6 !== null &&
    (v6 === "::1" || /^::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}$/.test(v6))
  )
}

/** True for 0.0.0.0 and every spelling of the IPv6 unspecified address. */
export function isUnspecifiedHost(host: string): boolean {
  const value = host.replace(/^\[|\]$/g, "")
  return value === "0.0.0.0" || canonicalIPv6(value) === "::"
}

const IPV4 =
  /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$/

/** An IPv4 or bare IPv6 literal. A host name is not one. */
export function isIpLiteral(host: string): boolean {
  return IPV4.test(host) || canonicalIPv6(host) !== null
}

/** The CLI stays authoritative; this only catches the rules the form can show. */
export function validateListenAddress(value: string): string | null {
  const parts = splitHostPort(value)
  if (!parts?.host) return "Use IP:port, for example 192.168.1.20:22022."
  if (!/^\d+$/.test(parts.port)) return "The port must be a number."
  const port = Number(parts.port)
  if (port < 1024 || port > 65535) return "The port must be 1024-65535."
  if (port === 2222) return "Port 2222 is reserved. Pick another port."
  return null
}

function isBareIPv6(host: string): boolean {
  if (!host.includes(":") || /[\s/[\]]/.test(host)) return false
  try {
    return new URL(`http://[${host}]/`).hostname !== ""
  } catch {
    return false
  }
}

export function validateAdvertisedHost(value: string): string | null {
  const host = value.trim()
  // A bare IPv6 address ends in digits that look like a port.
  if (!isBareIPv6(host) && /\s|\/|:\d+$/.test(host)) {
    return "Use a host name or IP address without a port or path."
  }
  if (["0.0.0.0", "::", "[::]"].includes(host)) {
    return "Clients cannot connect to a wildcard address. Use the name or IP they can reach."
  }
  return null
}

const ROOT_USERS = new Set(["root", "0"])

export function isRootUser(user: string): boolean {
  return ROOT_USERS.has(user.trim().toLowerCase())
}

/** Empty is allowed: the CLI then uses the workspace default non-root user. */
export function validateContainerUser(user: string): string | null {
  if (isRootUser(user)) {
    return "Remote access needs a non-root container user. root and 0 are not allowed."
  }
  return null
}

export const GRANT_STATE_LABELS: Record<GatewayGrantState, string> = {
  active: "Active",
  revoked: "Revoked",
  disabled: "Disabled",
  "workspace-disabled": "Waiting for this workspace to be exposed",
  "gateway-disabled": "Waiting for the gateway to start",
}

/** A grant that can still be turned on. Revoked is permanent. */
export function isUsableGrant(grant: GatewayGrant): boolean {
  return grant.state !== "revoked" && grant.state !== "disabled"
}

function sameWorkspace(
  item: { context: string; workspaceUid: string },
  ref: GatewayWorkspaceRef,
): boolean {
  return item.context === ref.context && item.workspaceUid === ref.expectedUid
}

export function grantsFor(
  grants: GatewayGrant[],
  ref: GatewayWorkspaceRef,
): GatewayGrant[] {
  return grants.filter((g) => sameWorkspace(g, ref))
}

export function connectionsFor(
  connections: GatewayConnection[],
  ref: GatewayWorkspaceRef,
  grants: GatewayGrant[],
): GatewayConnection[] {
  const ids = new Set(grants.map((g) => g.id))
  return connections.filter((c) => sameWorkspace(c, ref) && ids.has(c.grantId))
}

export function accessFor(
  access: GatewayWorkspaceAccess[],
  ref: GatewayWorkspaceRef,
): GatewayWorkspaceAccess | undefined {
  return access.find(
    (a) => a.context === ref.context && a.workspaceUid === ref.expectedUid,
  )
}

export function refKey(ref: GatewayWorkspaceRef): string {
  return `${ref.context}\u0000${ref.expectedUid}\u0000${ref.workspaceId}`
}

/** Why the toggle cannot turn on, or null when it can. */
export function exposeBlockReason(
  configured: boolean,
  grants: GatewayGrant[],
): string | null {
  if (!configured) {
    return "Set a listener address under Settings > Remote access first."
  }
  if (!grants.some(isUsableGrant)) {
    return "Add a key grant first. A revoked grant does not count."
  }
  return null
}
