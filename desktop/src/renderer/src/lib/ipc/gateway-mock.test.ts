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

  it("rejects text that is not a public key", async () => {
    expect(
      await call(GATEWAY_CHANNELS.grant, {
        ...workspace,
        label: "x",
        key: { kind: "text", text: "not a key" },
      }),
    ).toMatchObject({ ok: false, code: "invalid-request" })
  })

  it("keeps a picked key usable after a failed grant", async () => {
    const pick = await call<GatewayKeyPick>(GATEWAY_CHANNELS.pickPublicKey)
    const key = {
      kind: "file",
      pickToken: (pick as { value: GatewayKeyPick }).value.pickToken,
    }
    expect(
      await call(GATEWAY_CHANNELS.grant, {
        ...workspace,
        label: "x",
        key,
        user: "root",
      }),
    ).toMatchObject({ ok: false, grantSpecific: true })
    expect(
      await call(GATEWAY_CHANNELS.grant, {
        ...workspace,
        label: "x",
        key,
        user: "dev",
      }),
    ).toMatchObject({ ok: true })
    expect(
      await call(GATEWAY_CHANNELS.grant, { ...workspace, label: "x", key }),
    ).toMatchObject({ ok: false })
  })

  it.each([
    "999.1.2.3:22022",
    "10.0.0.5:2222",
    "10.0.0.5:70000",
    "10.0.0.5:80",
    "[0:0:0:0:0:0:0:1]:99999",
  ])("refuses to configure the listener %s", async (listen) => {
    expect(await call(GATEWAY_CHANNELS.configure, { listen })).toMatchObject({
      ok: false,
      code: "cli-failed",
    })
    expect(await call<GatewayStatus>(GATEWAY_CHANNELS.status)).toMatchObject({
      value: { configured: false },
    })
  })

  it("treats expanded and compressed IPv6 loopback alike", async () => {
    for (const listen of ["[::1]:22022", "[0:0:0:0:0:0:0:1]:22022"]) {
      expect(await call(GATEWAY_CHANNELS.configure, { listen })).toMatchObject({
        ok: true,
        value: { remoteReachable: false },
      })
    }
  })

  it("reports a host key only after the worker or a config created it", async () => {
    const fingerprint = async () =>
      (
        (await call<GatewayStatus>(GATEWAY_CHANNELS.status)) as {
          value: GatewayStatus
        }
      ).value.hostKeyFingerprint
    await call(GATEWAY_CHANNELS.configure, { listen: "10.0.0.5:22022" })
    expect(await fingerprint()).toBeUndefined()
    await call(GATEWAY_CHANNELS.start)
    await call(GATEWAY_CHANNELS.stop)
    expect(await fingerprint()).toEqual(expect.stringContaining("SHA256:"))
  })

  it("moves the live listener on rebind but not on an advertised-host save", async () => {
    seedGatewayListening("127.0.0.1:22022")
    await call(GATEWAY_CHANNELS.configure, { advertiseHost: "devbox.example" })
    expect(await call<GatewayStatus>(GATEWAY_CHANNELS.status)).toMatchObject({
      value: { worker: { listenAddress: "127.0.0.1:22022" } },
    })
    await call(GATEWAY_CHANNELS.configure, { listen: "192.168.1.20:22022" })
    expect(await call<GatewayStatus>(GATEWAY_CHANNELS.status)).toMatchObject({
      value: { worker: { listenAddress: "192.168.1.20:22022" } },
    })
  })

  it.each(["0.0.0.0:22022", "[0:0:0:0:0:0:0:0]:22022"])(
    "refuses client config for %s without an advertised host",
    async (listen) => {
      seedGatewayListening(listen)
      const grant = (await call<GatewayGrant>(GATEWAY_CHANNELS.grant, {
        ...workspace,
        label: "x",
        key: { kind: "text", text: KEY },
      })) as { value: GatewayGrant }
      expect(
        await call(GATEWAY_CHANNELS.config, { grantId: grant.value.id }),
      ).toMatchObject({ ok: false, grantSpecific: true })
      await call(GATEWAY_CHANNELS.configure, {
        advertiseHost: "devbox.example",
      })
      expect(
        await call(GATEWAY_CHANNELS.config, { grantId: grant.value.id }),
      ).toMatchObject({ ok: true, value: { host: "devbox.example" } })
    },
  )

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
