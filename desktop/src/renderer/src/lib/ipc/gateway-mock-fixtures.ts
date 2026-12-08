/**
 * Stateful in-memory stand-in for the gateway IPC, used by browser mock mode
 * and by Playwright. Defaults: not configured, worker disabled, no grants.
 */

import {
  isIpLiteral,
  isLoopbackAddress,
  isUnspecifiedHost,
  splitHostPort,
  validateContainerUser,
  validateListenAddress,
} from "$lib/components/gateway/gateway-state.js"
import type {
  GatewayClientConfig,
  GatewayConnection,
  GatewayEndpointView,
  GatewayErrorCode,
  GatewayFailure,
  GatewayGrant,
  GatewayGrantState,
  GatewayReply,
  GatewayStatus,
  GatewayWorkerView,
  GatewayWorkspaceAccess,
} from "$shared/gateway.js"
import { GATEWAY_CHANNELS, PUBLIC_KEY_LINE } from "$shared/gateway.js"

const DEFAULT_LISTEN = "127.0.0.1:22022"
const MOCK_HOST_FINGERPRINT =
  "SHA256:mockHostKeyFingerprint0000000000000000000000"
const MOCK_HOST_KEY_LINE =
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockHostKey0000000000000000000000000"

interface MockGrant extends GatewayGrant {
  revoked: boolean
}

interface MockState {
  configured: boolean
  endpoint: GatewayEndpointView
  worker: GatewayWorkerView
  grants: MockGrant[]
  access: GatewayWorkspaceAccess[]
  connections: GatewayConnection[]
  picks: Map<string, string>
  /** Set once the worker or a config request has created the host key. */
  hostKey: boolean
  nextError: { channel?: string; failure: Omit<GatewayFailure, "ok"> } | null
  pickResult: { fileName: string } | "cancel"
  seq: number
}

function freshState(): MockState {
  return {
    configured: false,
    endpoint: {
      gatewayId: "gw-mock",
      enabled: false,
      listenAddress: DEFAULT_LISTEN,
      advertisedHost: "",
      remoteReachable: false,
      generation: 0,
    },
    worker: { state: "disabled", appliedGeneration: 0 },
    grants: [],
    access: [],
    connections: [],
    picks: new Map(),
    hostKey: false,
    nextError: null,
    pickResult: { fileName: "id_ed25519.pub" },
    seq: 0,
  }
}

let state = freshState()

const isLoopback = isLoopbackAddress

function grantState(g: MockGrant): GatewayGrantState {
  if (g.revoked) return "revoked"
  const ws = state.access.find(
    (a) => a.context === g.context && a.workspaceUid === g.workspaceUid,
  )
  if (!ws?.enabled) return "workspace-disabled"
  if (!state.endpoint.enabled) return "gateway-disabled"
  return "active"
}

function publicGrant(g: MockGrant): GatewayGrant {
  const { revoked: _revoked, ...rest } = g
  return { ...rest, state: grantState(g) }
}

function ok<T>(value: T): GatewayReply<T> {
  return { ok: true, value }
}

function fail(
  code: GatewayErrorCode,
  message: string,
  grantSpecific = false,
): GatewayFailure {
  return grantSpecific
    ? { ok: false, code, message, grantSpecific }
    : { ok: false, code, message }
}

function str(args: Record<string, unknown>, key: string): string {
  const v = args[key]
  return typeof v === "string" ? v : ""
}

function listening(): GatewayWorkerView {
  return {
    state: "listening",
    listenAddress: state.endpoint.listenAddress,
    appliedGeneration: state.endpoint.generation,
    startedAt: new Date().toISOString(),
  }
}

function bumpGeneration() {
  state.endpoint = {
    ...state.endpoint,
    generation: state.endpoint.generation + 1,
  }
  if (state.worker.state === "listening")
    state.worker = {
      ...state.worker,
      appliedGeneration: state.endpoint.generation,
    }
}

type Handler = (args: Record<string, unknown>) => GatewayReply<unknown>

const handlers: Record<keyof typeof GATEWAY_CHANNELS, Handler> = {
  status: () => {
    const status: GatewayStatus = {
      configured: state.configured,
      worker: { ...state.worker },
    }
    if (state.configured) {
      status.gateway = { ...state.endpoint }
      if (state.hostKey) status.hostKeyFingerprint = MOCK_HOST_FINGERPRINT
    }
    return ok(status)
  },

  list: () =>
    ok({
      gateway: { ...state.endpoint },
      grants: state.grants.map(publicGrant),
      workspaces: state.access.map((a) => ({ ...a })),
    }),

  configure: (args) => {
    const listen = str(args, "listen")
    const host = str(args, "advertiseHost")
    if (!listen && !host)
      return fail(
        "invalid-request",
        "Set a listen address or an advertised host.",
      )
    if (listen) {
      const parts = splitHostPort(listen)
      if (!parts || !isIpLiteral(parts.host) || validateListenAddress(listen))
        return fail("cli-failed", `invalid listen address "${listen}"`)
    }
    state.configured = true
    const listenAddress = listen || state.endpoint.listenAddress
    state.endpoint = {
      ...state.endpoint,
      listenAddress,
      advertisedHost: host || state.endpoint.advertisedHost,
      remoteReachable: !isLoopback(listenAddress),
    }
    bumpGeneration()
    // A rebind moves the live listener. An advertised-host-only save does not.
    if (listen && state.worker.state === "listening")
      state.worker = { ...state.worker, listenAddress }
    return ok({ ...state.endpoint })
  },

  start: () => {
    state.configured = true
    state.endpoint = { ...state.endpoint, enabled: true }
    bumpGeneration()
    state.worker = listening()
    state.hostKey = true
    return ok({ ...state.worker })
  },

  stop: () => {
    state.endpoint = { ...state.endpoint, enabled: false }
    bumpGeneration()
    state.worker = { state: "disabled", appliedGeneration: 0 }
    state.connections = []
    return ok(null)
  },

  grant: (args) => {
    const key = args.key as
      | { kind?: string; text?: string; pickToken?: string }
      | undefined
    let pickToken = ""
    if (key?.kind === "file") {
      if (!key.pickToken || !state.picks.has(key.pickToken))
        return fail(
          "invalid-request",
          "The chosen key file expired. Choose it again.",
          true,
        )
      pickToken = key.pickToken
    } else if (key?.kind === "text") {
      const text = key.text ?? ""
      if (text.includes("PRIVATE KEY"))
        return fail(
          "invalid-request",
          "That is a private key. Provide the public key (.pub) only.",
          true,
        )
      if (!text.trim() || /[\r\n]./u.test(text.trim()))
        return fail(
          "invalid-request",
          "Provide exactly one public key on a single line.",
          true,
        )
      if (!PUBLIC_KEY_LINE.test(text.trim()))
        return fail(
          "invalid-request",
          "That does not look like an SSH public key.",
          true,
        )
    } else {
      return fail("invalid-request", "Choose a public key source.", true)
    }
    const account = str(args, "user")
    const accountError = account ? validateContainerUser(account) : null
    if (accountError) return fail("invalid-request", accountError, true)
    // A failed grant keeps the pick so the user can fix the form and retry.
    if (pickToken) state.picks.delete(pickToken)
    state.configured = true
    state.seq += 1
    const context = str(args, "context")
    const workspaceUid = str(args, "expectedUid")
    const grant: MockGrant = {
      id: `grant-${String(state.seq).padStart(4, "0")}`,
      label: str(args, "label"),
      context,
      workspaceId: str(args, "workspaceId"),
      workspaceUid,
      user: str(args, "user") || "vscode",
      uid: 1000,
      gid: 1000,
      fingerprint: `SHA256:mockClientKey${String(state.seq).padStart(4, "0")}`,
      state: "workspace-disabled",
      createdAt: new Date().toISOString(),
      revoked: false,
    }
    state.grants.push(grant)
    return ok(publicGrant(grant))
  },

  setWorkspaceAccess: (args) => {
    const context = str(args, "context")
    const workspaceUid = str(args, "expectedUid")
    const enabled = args.enabled === true
    state.configured = true
    const existing = state.access.find(
      (a) => a.context === context && a.workspaceUid === workspaceUid,
    )
    if (existing) existing.enabled = enabled
    else state.access.push({ context, workspaceUid, enabled })
    bumpGeneration()
    if (!enabled)
      state.connections = state.connections.filter(
        (c) => !(c.context === context && c.workspaceUid === workspaceUid),
      )
    return ok({ context, workspaceUid, enabled })
  },

  revoke: (args) => {
    const grant = state.grants.find((g) => g.id === str(args, "grantId"))
    if (!grant) return fail("cli-failed", "grant not found", true)
    grant.revoked = true
    state.connections = state.connections.filter((c) => c.grantId !== grant.id)
    bumpGeneration()
    return ok(null)
  },

  config: (args) => {
    const grant = state.grants.find((g) => g.id === str(args, "grantId"))
    if (!grant || grant.revoked)
      return fail(
        "cli-failed",
        `grant "${str(args, "grantId")}" not found or revoked`,
        true,
      )
    const listenHost = state.endpoint.listenAddress.replace(/:\d+$/u, "")
    if (!state.endpoint.advertisedHost && isUnspecifiedHost(listenHost))
      return fail(
        "cli-failed",
        "the gateway listens on all interfaces; set the host clients use with `devsy gateway configure --advertise-host HOST`",
        true,
      )
    state.hostKey = true
    const [host, port] = state.endpoint.advertisedHost
      ? [
          state.endpoint.advertisedHost,
          state.endpoint.listenAddress.split(":").pop() ?? "22022",
        ]
      : [listenHost, state.endpoint.listenAddress.split(":").pop() ?? "22022"]
    const alias = `devsy-gateway-${state.endpoint.gatewayId}`
    const config: GatewayClientConfig = {
      grantId: grant.id,
      host,
      port,
      user: grant.id,
      hostKeyAlias: alias,
      hostKeyLine: MOCK_HOST_KEY_LINE,
      hostKeyFingerprint: MOCK_HOST_FINGERPRINT,
      clientKeyFingerprint: grant.fingerprint,
      sshConfig: [
        `Host ${grant.workspaceId}-${grant.id}`,
        `  HostName ${host}`,
        `  Port ${port}`,
        `  User ${grant.id}`,
        "  IdentityFile ~/.ssh/YOUR_PRIVATE_KEY",
        "  IdentitiesOnly yes",
        `  HostKeyAlias ${alias}`,
        "  UserKnownHostsFile ~/.ssh/devsy-gateway-known-hosts",
        "  StrictHostKeyChecking yes",
        "  ForwardAgent no",
        "",
      ].join("\n"),
      knownHostsLine: `${alias} ${MOCK_HOST_KEY_LINE}`,
    }
    if (!state.endpoint.advertisedHost && !state.endpoint.remoteReachable)
      config.note =
        "The gateway listens on loopback, so this works from this machine only."
    return ok(config)
  },

  sessions: () => ok(state.connections.map((c) => ({ ...c }))),

  disconnect: (args) => {
    const id = str(args, "connectionId")
    if (!state.connections.some((c) => c.id === id))
      return fail("cli-failed", `connection "${id}" not found`)
    state.connections = state.connections.filter((c) => c.id !== id)
    return ok(null)
  },

  pickPublicKey: () => {
    if (state.pickResult === "cancel") return ok(null)
    state.seq += 1
    const pickToken = `mock-pick-${state.seq}`
    state.picks.set(pickToken, state.pickResult.fileName)
    return ok({ pickToken, fileName: state.pickResult.fileName })
  },
}

/** Channel to handler map for mock.ts. Honors an injected next error. */
export const gatewayMockHandlers: Record<
  string,
  (args: Record<string, unknown>) => unknown
> = Object.fromEntries(
  (
    Object.entries(GATEWAY_CHANNELS) as [
      keyof typeof GATEWAY_CHANNELS,
      string,
    ][]
  ).map(([name, channel]) => [
    channel,
    (args: Record<string, unknown>) => {
      const injected = state.nextError
      if (injected && (!injected.channel || injected.channel === channel)) {
        state.nextError = null
        const { code, message, grantSpecific } = injected.failure
        return fail(code, message, grantSpecific === true)
      }
      return handlers[name](args)
    },
  ]),
)

export function resetGatewayMock(): void {
  state = freshState()
}

/** Configured, enabled, worker listening on the given address. */
export function seedGatewayListening(listenAddress = DEFAULT_LISTEN): void {
  state.configured = true
  state.endpoint = {
    ...state.endpoint,
    enabled: true,
    listenAddress,
    remoteReachable: !isLoopback(listenAddress),
    generation: Math.max(1, state.endpoint.generation),
  }
  state.worker = listening()
  state.hostKey = true
}

export function seedGatewayWorker(worker: GatewayWorkerView): void {
  state.configured = true
  state.worker = { ...worker }
  if (worker.state === "listening") state.hostKey = true
}

export function seedGatewayGrants(
  grants: Omit<GatewayGrant, "state">[],
  access: GatewayWorkspaceAccess[] = [],
): void {
  state.configured = true
  state.grants = grants.map((g) => ({ ...g, state: "active", revoked: false }))
  state.access = access.map((a) => ({ ...a }))
}

export function seedGatewayConnections(connections: GatewayConnection[]): void {
  state.connections = connections.map((c) => ({ ...c }))
}

/** Fail the next call (any channel, or only `channel`) with this failure. */
export function failNextGatewayCall(
  failure: Omit<GatewayFailure, "ok">,
  channel?: string,
): void {
  state.nextError = { channel, failure }
}

/** What the next key picker call does: choose a file name, or cancel. */
export function setGatewayPickResult(
  result: { fileName: string } | "cancel",
): void {
  state.pickResult = result
}

// Playwright drives the mock page through this handle.
if (typeof window !== "undefined") {
  Object.assign(window, {
    __devsyGatewayMock: {
      reset: resetGatewayMock,
      seedListening: seedGatewayListening,
      seedWorker: seedGatewayWorker,
      seedGrants: seedGatewayGrants,
      seedConnections: seedGatewayConnections,
      failNext: failNextGatewayCall,
      setPickResult: setGatewayPickResult,
    },
  })
}
