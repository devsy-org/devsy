import type {
  GatewayGrant,
  GatewayList,
  GatewayStatus,
  GatewayWorkerState,
} from "$shared/gateway.js"

export function status(
  state: GatewayWorkerState,
  extra: Partial<GatewayStatus> = {},
  worker: Partial<GatewayStatus["worker"]> = {},
): GatewayStatus {
  return {
    configured: state !== "disabled",
    gateway: {
      gatewayId: "gw1",
      enabled: state !== "disabled",
      listenAddress: "192.168.1.20:22022",
      advertisedHost: "devbox.example.net",
      remoteReachable: true,
      generation: 1,
    },
    worker: { state, appliedGeneration: 1, ...worker },
    ...extra,
  }
}

export function grant(overrides: Partial<GatewayGrant> = {}): GatewayGrant {
  return {
    id: "g-0123456789abcdef0123456789abcdef",
    label: "workstation",
    context: "default",
    workspaceId: "api",
    workspaceUid: "u1",
    user: "dev",
    uid: 1000,
    gid: 1000,
    fingerprint: "SHA256:abc123",
    state: "active",
    createdAt: "2026-01-01T00:00:00Z",
    ...overrides,
  }
}

export function list(
  grants: GatewayGrant[] = [],
  enabled = false,
): GatewayList {
  return {
    gateway: status("listening").gateway as GatewayList["gateway"],
    grants,
    workspaces: [{ context: "default", workspaceUid: "u1", enabled }],
  }
}

/** Mimics the wrapper's error shape without importing it. */
export function gatewayError(message: string, grantSpecific = false): Error {
  return Object.assign(new Error(message), {
    code: "cli-failed",
    grantSpecific,
  })
}
