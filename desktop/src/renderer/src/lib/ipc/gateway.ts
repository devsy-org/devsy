import type {
  GatewayClientConfig,
  GatewayConfigRequest,
  GatewayConfigureRequest,
  GatewayConnection,
  GatewayDisconnectRequest,
  GatewayEndpointView,
  GatewayErrorCode,
  GatewayFailure,
  GatewayGrant,
  GatewayGrantRequest,
  GatewayKeyPick,
  GatewayList,
  GatewayReply,
  GatewayRevokeRequest,
  GatewayStatus,
  GatewayWorkerView,
  GatewayWorkspaceAccess,
  GatewayWorkspaceAccessRequest,
} from "$shared/gateway.js"
import { GATEWAY_CHANNELS } from "$shared/gateway.js"
import { invoke } from "./bridge.js"

export class GatewayError extends Error {
  code: GatewayErrorCode
  grantSpecific: boolean

  constructor(failure: Omit<GatewayFailure, "ok">) {
    super(failure.message)
    this.name = "GatewayError"
    this.code = failure.code
    this.grantSpecific = failure.grantSpecific === true
  }
}

function cancelled(): GatewayError {
  return new GatewayError({ code: "cancelled", message: "Request cancelled." })
}

function isReply(value: unknown): value is GatewayReply<unknown> {
  return (
    !!value &&
    typeof value === "object" &&
    typeof (value as { ok?: unknown }).ok === "boolean"
  )
}

/** Rejects when the signal aborts. The underlying request keeps running. */
function untilAborted<T>(pending: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(cancelled())
    signal.addEventListener("abort", onAbort, { once: true })
    pending.then(resolve, reject).finally(() => {
      signal.removeEventListener("abort", onAbort)
    })
  })
}

async function call<T>(
  channel: string,
  args?: Record<string, unknown>,
  signal?: AbortSignal,
): Promise<T> {
  if (signal?.aborted) throw cancelled()
  let reply: unknown
  try {
    const pending = invoke<unknown>(channel, args)
    reply = signal ? await untilAborted(pending, signal) : await pending
  } catch (err) {
    if (err instanceof GatewayError) throw err
    throw new GatewayError({
      code: "cli-failed",
      message: err instanceof Error ? err.message : "The request failed.",
    })
  }
  if (!isReply(reply))
    throw new GatewayError({
      code: "cli-failed",
      message: "The app returned an unexpected reply.",
    })
  if (!reply.ok) throw new GatewayError(reply)
  return reply.value as T
}

export function gatewayStatus(signal?: AbortSignal): Promise<GatewayStatus> {
  return call(GATEWAY_CHANNELS.status, undefined, signal)
}

export function gatewayList(signal?: AbortSignal): Promise<GatewayList> {
  return call(GATEWAY_CHANNELS.list, undefined, signal)
}

export function gatewayConfigure(
  req: GatewayConfigureRequest,
): Promise<GatewayEndpointView> {
  return call(GATEWAY_CHANNELS.configure, { ...req })
}

export function gatewayStart(): Promise<GatewayWorkerView> {
  return call(GATEWAY_CHANNELS.start)
}

export async function gatewayStop(): Promise<void> {
  await call(GATEWAY_CHANNELS.stop)
}

export function gatewayGrant(req: GatewayGrantRequest): Promise<GatewayGrant> {
  return call(GATEWAY_CHANNELS.grant, { ...req })
}

export function gatewaySetWorkspaceAccess(
  req: GatewayWorkspaceAccessRequest,
): Promise<GatewayWorkspaceAccess> {
  return call(GATEWAY_CHANNELS.setWorkspaceAccess, { ...req })
}

export async function gatewayRevoke(req: GatewayRevokeRequest): Promise<void> {
  await call(GATEWAY_CHANNELS.revoke, { ...req })
}

export function gatewayConfig(
  req: GatewayConfigRequest,
): Promise<GatewayClientConfig> {
  return call(GATEWAY_CHANNELS.config, { ...req })
}

export function gatewaySessions(
  signal?: AbortSignal,
): Promise<GatewayConnection[]> {
  return call(GATEWAY_CHANNELS.sessions, undefined, signal)
}

export async function gatewayDisconnect(
  req: GatewayDisconnectRequest,
): Promise<void> {
  await call(GATEWAY_CHANNELS.disconnect, { ...req })
}

/** Opens the main-process file picker. Resolves null when the user cancels. */
export function gatewayPickPublicKey(): Promise<GatewayKeyPick | null> {
  return call(GATEWAY_CHANNELS.pickPublicKey)
}
