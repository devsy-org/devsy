import { beforeEach, describe, expect, it } from "vitest"
import { mockInvoke, resetTauriMocks } from "$lib/__mocks__/tauri.js"
import { GATEWAY_CHANNELS } from "$shared/gateway.js"
import {
  GatewayError,
  gatewayConfig,
  gatewayConfigure,
  gatewayDisconnect,
  gatewayGrant,
  gatewayList,
  gatewayPickPublicKey,
  gatewayRevoke,
  gatewaySessions,
  gatewaySetWorkspaceAccess,
  gatewayStart,
  gatewayStatus,
  gatewayStop,
} from "./gateway.js"

const workspace = {
  workspaceId: "app",
  context: "default",
  expectedUid: "uid-1",
}

describe("gateway IPC wrappers", () => {
  beforeEach(() => {
    resetTauriMocks()
  })

  it("unwraps ok replies and sends the right channel and payload", async () => {
    mockInvoke.mockResolvedValue({ ok: true, value: { configured: false } })
    expect(await gatewayStatus()).toEqual({ configured: false })
    expect(mockInvoke).toHaveBeenLastCalledWith(
      GATEWAY_CHANNELS.status,
      undefined,
    )

    mockInvoke.mockResolvedValue({ ok: true, value: { ok: 1 } })
    await gatewayConfigure({ listen: "127.0.0.1:22022" })
    expect(mockInvoke).toHaveBeenLastCalledWith(GATEWAY_CHANNELS.configure, {
      listen: "127.0.0.1:22022",
    })
    await gatewayGrant({
      ...workspace,
      label: "laptop",
      key: { kind: "file", pickToken: "t" },
    })
    expect(mockInvoke).toHaveBeenLastCalledWith(GATEWAY_CHANNELS.grant, {
      ...workspace,
      label: "laptop",
      key: { kind: "file", pickToken: "t" },
    })
    await gatewaySetWorkspaceAccess({ ...workspace, enabled: true })
    await gatewayConfig({ grantId: "g" })
    expect(mockInvoke).toHaveBeenLastCalledWith(GATEWAY_CHANNELS.config, {
      grantId: "g",
    })
    await gatewayList()
    await gatewayStart()
    await gatewaySessions()
  })

  it("resolves void calls and a cancelled picker", async () => {
    mockInvoke.mockResolvedValue({ ok: true, value: null })
    await expect(gatewayStop()).resolves.toBeUndefined()
    await expect(gatewayRevoke({ grantId: "g" })).resolves.toBeUndefined()
    await expect(
      gatewayDisconnect({ connectionId: "c" }),
    ).resolves.toBeUndefined()
    await expect(gatewayPickPublicKey()).resolves.toBeNull()
  })

  it("throws GatewayError with the code, message and grant scope", async () => {
    mockInvoke.mockResolvedValue({
      ok: false,
      code: "cli-failed",
      message: 'user "x" not found',
      grantSpecific: true,
    })
    const error = await gatewayRevoke({ grantId: "g" }).catch((e) => e)
    expect(error).toBeInstanceOf(GatewayError)
    expect(error).toMatchObject({
      code: "cli-failed",
      message: 'user "x" not found',
      grantSpecific: true,
    })

    mockInvoke.mockResolvedValue({
      ok: false,
      code: "untrusted-sender",
      message: "no",
    })
    expect(await gatewayStatus().catch((e) => e)).toMatchObject({
      code: "untrusted-sender",
      grantSpecific: false,
    })
  })

  it("wraps a rejected invoke and a malformed reply", async () => {
    mockInvoke.mockRejectedValue(new Error("ipc down"))
    expect(await gatewayStart().catch((e) => e)).toMatchObject({
      name: "GatewayError",
      code: "cli-failed",
      message: "ipc down",
    })
    mockInvoke.mockResolvedValue("nonsense")
    expect(await gatewayStart().catch((e) => e)).toBeInstanceOf(GatewayError)
  })
})

describe("gateway read abort semantics", () => {
  beforeEach(() => {
    resetTauriMocks()
  })

  function deferred() {
    let resolve!: (value: unknown) => void
    const promise = new Promise((r) => {
      resolve = r
    })
    return { promise, resolve }
  }

  it.each([
    ["status", (s: AbortSignal) => gatewayStatus(s)],
    ["list", (s: AbortSignal) => gatewayList(s)],
    ["sessions", (s: AbortSignal) => gatewaySessions(s)],
  ])(
    "%s rejects with cancelled when aborted while waiting",
    async (_n, call) => {
      const pending = deferred()
      mockInvoke.mockReturnValue(pending.promise)
      const controller = new AbortController()
      const result = call(controller.signal).catch((e) => e)
      controller.abort()
      expect(await result).toMatchObject({
        name: "GatewayError",
        code: "cancelled",
      })
      // The request itself is left alone: nothing tells the main process to stop.
      expect(mockInvoke).toHaveBeenCalledTimes(1)
      pending.resolve({ ok: true, value: [] })
    },
  )

  it("rejects at once when the signal is already aborted, without invoking", async () => {
    const controller = new AbortController()
    controller.abort()
    expect(
      await gatewayStatus(controller.signal).catch((e) => e),
    ).toMatchObject({
      code: "cancelled",
    })
    expect(mockInvoke).not.toHaveBeenCalled()
  })

  it("returns the value when the request settles before the abort", async () => {
    mockInvoke.mockResolvedValue({ ok: true, value: [] })
    const controller = new AbortController()
    await expect(gatewaySessions(controller.signal)).resolves.toEqual([])
    controller.abort()
  })

  it("mutations take no signal and run to completion", async () => {
    const pending = deferred()
    mockInvoke.mockReturnValue(pending.promise)
    const result = gatewayStart()
    pending.resolve({
      ok: true,
      value: { state: "listening", appliedGeneration: 1 },
    })
    await expect(result).resolves.toMatchObject({ state: "listening" })
  })
})
