import { beforeEach, describe, expect, it } from "vitest"
import type {
  GatewayGrant,
  GatewayKeyPick,
  GatewayReply,
  GatewayStatus,
} from "$shared/gateway.js"
import { GATEWAY_CHANNELS } from "$shared/gateway.js"
import {
  failNextGatewayCall,
  resetGatewayMock,
  seedGatewayListening,
} from "./gateway-mock-fixtures.js"
import { invoke } from "./mock.js"

const KEY =
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleKeyData0000000000000000000 me@laptop"
const workspace = {
  workspaceId: "app",
  context: "default",
  expectedUid: "uid-1",
}

const call = <T>(channel: string, args?: Record<string, unknown>) =>
  invoke<GatewayReply<T>>(channel, args)

describe("gateway mock", () => {
  beforeEach(() => resetGatewayMock())

  it("starts unconfigured with the worker disabled and no grants", async () => {
    const status = await call<GatewayStatus>(GATEWAY_CHANNELS.status)
    expect(status).toMatchObject({
      ok: true,
      value: { configured: false, worker: { state: "disabled" } },
    })
    expect(await call(GATEWAY_CHANNELS.list)).toMatchObject({
      ok: true,
      value: { grants: [], workspaces: [] },
    })
  })

  it("walks grant, enable, start, config and revoke", async () => {
    const grant = await call<GatewayGrant>(GATEWAY_CHANNELS.grant, {
      ...workspace,
      label: "laptop",
      key: { kind: "text", text: KEY },
    })
    expect(grant).toMatchObject({
      ok: true,
      value: { state: "workspace-disabled" },
    })
    const id = (grant as { value: GatewayGrant }).value.id

    await call(GATEWAY_CHANNELS.setWorkspaceAccess, {
      ...workspace,
      enabled: true,
    })
    const list = await call<{ grants: GatewayGrant[] }>(GATEWAY_CHANNELS.list)
    expect(list).toMatchObject({
      value: { grants: [{ state: "gateway-disabled" }] },
    })

    await call(GATEWAY_CHANNELS.start)
    expect(await call<GatewayStatus>(GATEWAY_CHANNELS.status)).toMatchObject({
      value: { worker: { state: "listening" } },
    })
    expect(await call(GATEWAY_CHANNELS.config, { grantId: id })).toMatchObject({
      ok: true,
      value: { grantId: id, note: expect.any(String) },
    })

    await call(GATEWAY_CHANNELS.revoke, { grantId: id })
    expect(await call(GATEWAY_CHANNELS.config, { grantId: id })).toMatchObject({
      ok: false,
      grantSpecific: true,
    })
  })

  it("rejects a private key and an unknown pick token", async () => {
    expect(
      await call(GATEWAY_CHANNELS.grant, {
        ...workspace,
        label: "x",
        key: { kind: "text", text: "-----BEGIN OPENSSH PRIVATE KEY-----\nx" },
      }),
    ).toMatchObject({ ok: false, code: "invalid-request" })
    const pick = await call<GatewayKeyPick>(GATEWAY_CHANNELS.pickPublicKey)
    const token = (pick as { value: GatewayKeyPick }).value.pickToken
    const file = {
      ...workspace,
      label: "x",
      key: { kind: "file", pickToken: token },
    }
    expect(await call(GATEWAY_CHANNELS.grant, file)).toMatchObject({ ok: true })
    expect(await call(GATEWAY_CHANNELS.grant, file)).toMatchObject({
      ok: false,
    })
  })

  it("injects the next error once", async () => {
    seedGatewayListening("192.168.1.5:22022")
    failNextGatewayCall(
      { code: "cli-failed", message: "boom" },
      GATEWAY_CHANNELS.stop,
    )
    expect(await call(GATEWAY_CHANNELS.status)).toMatchObject({ ok: true })
    expect(await call(GATEWAY_CHANNELS.stop)).toMatchObject({
      ok: false,
      message: "boom",
    })
    expect(await call(GATEWAY_CHANNELS.stop)).toMatchObject({ ok: true })
  })
})
