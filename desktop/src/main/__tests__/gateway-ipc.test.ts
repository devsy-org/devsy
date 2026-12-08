// @vitest-environment node
import { mkdtemp, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { BrowserWindow, IpcMainInvokeEvent } from "electron"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { GATEWAY_CHANNELS } from "../../shared/gateway.js"
import { createGatewayService, type GatewayCli } from "../gateway.js"
import { registerGatewayIpc } from "../gateway-ipc.js"

const DOC = "file:///app/dist/renderer/index.html"
const KEY =
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleKeyData0000000000000000000 me@laptop"
const SECRET_PATH_PART = "very-private-dir"

type Handler = (event: IpcMainInvokeEvent, args?: unknown) => Promise<unknown>

function windowFixture(frameURL = DOC) {
  const frame = { url: frameURL }
  const contents = { isDestroyed: () => false, mainFrame: frame }
  const win = {
    isDestroyed: () => false,
    webContents: contents,
  } as unknown as BrowserWindow
  const event = {
    sender: contents,
    senderFrame: frame,
  } as unknown as IpcMainInvokeEvent
  return { win, event, contents, frame }
}

type Run = (
  args: string[],
  options?: { maxBuffer?: number; signal?: AbortSignal },
) => Promise<unknown>

function setup(run: Run = async () => ({})) {
  const handlers = new Map<string, Handler>()
  const trusted = windowFixture()
  const cli = { run: vi.fn(run) } as unknown as GatewayCli & {
    run: ReturnType<typeof vi.fn>
  }
  const service = createGatewayService({ cli, currentContext: () => "default" })
  const showOpenDialog = vi.fn(async () => ({
    canceled: true,
    filePaths: [] as string[],
  }))
  registerGatewayIpc({
    ipcMain: {
      handle: (channel: string, handler: Handler) =>
        void handlers.set(channel, handler),
    },
    getMainWindow: () => trusted.win,
    secretDocumentURL: DOC,
    service,
    showOpenDialog,
  })
  return { handlers, trusted, cli, service, showOpenDialog }
}

const validArgs: Record<string, unknown> = {
  configure: { listen: "127.0.0.1:22022" },
  grant: {
    workspaceId: "app",
    context: "default",
    expectedUid: "uid-1",
    label: "laptop",
    key: { kind: "text", text: KEY },
  },
  setWorkspaceAccess: {
    workspaceId: "app",
    context: "default",
    expectedUid: "uid-1",
    enabled: true,
  },
  revoke: { grantId: "g-1" },
  config: { grantId: "g-1" },
  disconnect: { connectionId: "c1" },
}

describe("gateway IPC sender policy", () => {
  it("registers every channel", () => {
    const { handlers } = setup()
    expect([...handlers.keys()].sort()).toEqual(
      Object.values(GATEWAY_CHANNELS).sort(),
    )
  })

  describe.each([
    ["a foreign document", () => windowFixture("https://example.com/").event],
    ["a different window", () => windowFixture().event],
    [
      "a subframe",
      () => {
        const base = windowFixture()
        return {
          sender: base.contents,
          senderFrame: { url: DOC },
        } as unknown as IpcMainInvokeEvent
      },
    ],
    [
      "a missing frame",
      () =>
        ({ sender: windowFixture().contents }) as unknown as IpcMainInvokeEvent,
    ],
  ])("sender from %s", (_name, makeEvent) => {
    it.each(Object.entries(GATEWAY_CHANNELS))(
      "rejects %s",
      async (name, channel) => {
        const { handlers, cli, showOpenDialog } = setup()
        const reply = await handlers.get(channel)?.(
          makeEvent(),
          validArgs[name],
        )
        expect(reply).toMatchObject({ ok: false, code: "untrusted-sender" })
        expect(cli.run).not.toHaveBeenCalled()
        expect(showOpenDialog).not.toHaveBeenCalled()
      },
    )
  })

  it("rejects when there is no window", async () => {
    const handlers = new Map<string, Handler>()
    const cli = { run: vi.fn() } as unknown as GatewayCli
    registerGatewayIpc({
      ipcMain: { handle: (c: string, h: Handler) => void handlers.set(c, h) },
      getMainWindow: () => null,
      secretDocumentURL: DOC,
      service: createGatewayService({ cli, currentContext: () => "default" }),
      showOpenDialog: vi.fn(),
    })
    for (const channel of Object.values(GATEWAY_CHANNELS))
      expect(
        await handlers.get(channel)?.(windowFixture().event),
      ).toMatchObject({
        code: "untrusted-sender",
      })
  })
})

describe("gateway IPC trusted calls", () => {
  it("returns service replies and never throws", async () => {
    const { handlers, trusted } = setup(async () => ({
      configured: false,
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    expect(
      await handlers.get(GATEWAY_CHANNELS.status)?.(trusted.event),
    ).toMatchObject({
      ok: true,
      value: { configured: false, worker: { state: "disabled" } },
    })

    const throwing = setup()
    throwing.service.grant = vi.fn(async () => {
      throw new Error("kaboom")
    })
    const reply = await throwing.handlers.get(GATEWAY_CHANNELS.grant)?.(
      throwing.trusted.event,
      {},
    )
    expect(reply).toMatchObject({
      ok: false,
      code: "cli-failed",
      grantSpecific: true,
    })
  })

  it("rejects bad input without spawning the CLI", async () => {
    const { handlers, trusted, cli } = setup()
    for (const [name, args] of [
      ["revoke", { grantId: "--all" }],
      ["disconnect", { connectionId: "a\nb" }],
      ["config", undefined],
      ["configure", { listen: "-x" }],
      ["grant", { ...(validArgs.grant as object), label: "-x" }],
    ] as const) {
      const reply = await handlers.get(GATEWAY_CHANNELS[name])?.(
        trusted.event,
        args,
      )
      expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
    }
    expect(cli.run).not.toHaveBeenCalled()
  })

  describe("key picker", () => {
    let dir: string
    beforeEach(async () => {
      dir = await mkdtemp(join(tmpdir(), `${SECRET_PATH_PART}-`))
    })
    afterEach(async () => {
      await rm(dir, { recursive: true, force: true })
    })

    it("returns null on cancel", async () => {
      const { handlers, trusted } = setup()
      expect(
        await handlers.get(GATEWAY_CHANNELS.pickPublicKey)?.(trusted.event),
      ).toEqual({
        ok: true,
        value: null,
      })
    })

    it("hands the renderer a token and a base name, and the token works once", async () => {
      const keyFile = join(dir, "work.pub")
      await writeFile(keyFile, `${KEY}\n`)
      const { handlers, trusted, showOpenDialog, cli } = setup(async (args) =>
        args[0] === "workspace"
          ? [{ id: "app", uid: "uid-1" }]
          : {
              id: "g-1",
              label: "laptop",
              context: "default",
              workspaceId: "app",
              workspaceUid: "uid-1",
              user: "vscode",
              uid: 1000,
              gid: 1000,
              fingerprint: "SHA256:abc",
              state: "workspace-disabled",
              createdAt: "2026-01-01T00:00:00Z",
            },
      )
      showOpenDialog.mockResolvedValueOnce({
        canceled: false,
        filePaths: [keyFile],
      })

      const pick = (await handlers.get(GATEWAY_CHANNELS.pickPublicKey)?.(
        trusted.event,
      )) as {
        ok: true
        value: { pickToken: string; fileName: string }
      }
      expect(pick.value.fileName).toBe("work.pub")
      expect(Object.keys(pick.value).sort()).toEqual(["fileName", "pickToken"])
      expect(JSON.stringify(pick)).not.toContain(SECRET_PATH_PART)

      const grant = (args: unknown) =>
        handlers.get(GATEWAY_CHANNELS.grant)?.(trusted.event, args)
      const request = {
        ...(validArgs.grant as object),
        key: { kind: "file", pickToken: pick.value.pickToken },
      }
      const first = await grant(request)
      expect(first).toMatchObject({ ok: true, value: { id: "g-1" } })
      expect(JSON.stringify(first)).not.toContain(SECRET_PATH_PART)
      const callsAfterFirst = cli.run.mock.calls.length
      expect(await grant(request)).toMatchObject({
        ok: false,
        code: "invalid-request",
        grantSpecific: true,
      })
      expect(cli.run.mock.calls.length).toBe(callsAfterFirst)
    })

    it("does not accept a path in place of a token", async () => {
      const keyFile = join(dir, "work.pub")
      await writeFile(keyFile, `${KEY}\n`)
      const { handlers, trusted, cli } = setup()
      const reply = await handlers.get(GATEWAY_CHANNELS.grant)?.(
        trusted.event,
        {
          ...(validArgs.grant as object),
          key: { kind: "file", pickToken: keyFile },
        },
      )
      expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
      expect(cli.run).not.toHaveBeenCalled()
    })
  })

  it("never returns a private key or a control socket path", async () => {
    const { handlers, trusted } = setup(async (args) => {
      if (args[0] === "workspace") return [{ id: "app", uid: "uid-1" }]
      throw Object.assign(new Error("failed"), {
        cliError: { code: "X", message: "grant failed" },
      })
    })
    const reply = await handlers.get(GATEWAY_CHANNELS.grant)?.(trusted.event, {
      ...(validArgs.grant as object),
      key: {
        kind: "text",
        text: "-----BEGIN OPENSSH PRIVATE KEY-----\nTOPSECRET\n-----END OPENSSH PRIVATE KEY-----",
      },
    })
    const text = JSON.stringify(reply)
    expect(text).not.toContain("TOPSECRET")
    expect(text).not.toContain("PRIVATE KEY-----")
    expect(text).not.toMatch(/\.sock/u)
  })
})
