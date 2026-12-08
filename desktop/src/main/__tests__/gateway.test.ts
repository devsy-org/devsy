// @vitest-environment node
import { execFileSync } from "node:child_process"
import {
  mkdir,
  mkdtemp,
  readdir,
  readFile,
  rm,
  stat,
  writeFile,
} from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  createGatewayService,
  type GatewayCli,
  type GatewayService,
  validatePublicKeyText,
} from "../gateway.js"

const KEY =
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleKeyData0000000000000000000 me@laptop"
const ENDPOINT = {
  gatewayId: "gw1",
  enabled: true,
  listenAddress: "127.0.0.1:22022",
  advertisedHost: "",
  remoteReachable: false,
  generation: 3,
}
const GRANT = {
  id: "g-1",
  label: "laptop",
  context: "default",
  workspaceId: "app",
  workspaceUid: "uid-1",
  user: "vscode",
  uid: 1000,
  gid: 1000,
  fingerprint: "SHA256:abc",
  state: "active",
  createdAt: "2026-01-01T00:00:00Z",
}

type Run = (
  args: string[],
  options?: { maxBuffer?: number; signal?: AbortSignal },
) => Promise<unknown>

function setup(run: Run, extra: { now?: () => number; tmpRoot?: string } = {}) {
  const cli = { run: vi.fn(run) } as unknown as GatewayCli & {
    run: ReturnType<typeof vi.fn>
  }
  const service = createGatewayService({
    cli,
    currentContext: () => "default",
    now: extra.now,
    tmpRoot: extra.tmpRoot ? () => extra.tmpRoot as string : undefined,
  })
  return { cli, service }
}

const workspaceListing = (uid = "uid-1") => [
  { id: "app", uid, context: "default" },
]

/** Answers `workspace list` with one workspace and everything else with `answer`. */
function router(answer: (args: string[]) => unknown, uid = "uid-1"): Run {
  return async (args) =>
    args[0] === "workspace" ? workspaceListing(uid) : answer(args)
}

describe("gateway adapter status mapping", () => {
  it("maps a stopped worker with the saved choice off to disabled", async () => {
    const { service } = setup(async () => ({
      configured: true,
      gateway: { ...ENDPOINT, enabled: false },
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    const reply = await service.status()
    expect(reply).toMatchObject({
      ok: true,
      value: { worker: { state: "disabled" } },
    })
  })

  it("maps an unconfigured host to disabled", async () => {
    const { service } = setup(async () => ({
      configured: false,
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    const reply = await service.status()
    expect(reply).toMatchObject({
      ok: true,
      value: { configured: false, worker: { state: "disabled" } },
    })
  })

  it.each(["starting", "listening", "bind-failed", "unreachable"])(
    "passes %s through",
    async (state) => {
      const { service } = setup(async () => ({
        configured: true,
        gateway: ENDPOINT,
        worker: {
          state,
          appliedGeneration: 3,
          error: state === "bind-failed" ? "in use" : "",
        },
        hostKeyFingerprint: "SHA256:host",
      }))
      const reply = await service.status()
      expect(reply).toMatchObject({
        ok: true,
        value: { worker: { state }, hostKeyFingerprint: "SHA256:host" },
      })
    },
  )

  it("keeps stopped when the saved choice is on", async () => {
    const { service } = setup(async () => ({
      configured: true,
      gateway: ENDPOINT,
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    expect(await service.status()).toMatchObject({
      value: { worker: { state: "stopped" } },
    })
  })

  it("never reports listening for an unknown worker state or from config alone", async () => {
    const { service } = setup(async () => ({
      configured: true,
      gateway: ENDPOINT,
      worker: { state: "ready-ish", appliedGeneration: 3 },
    }))
    const reply = await service.status()
    expect(reply).toMatchObject({
      ok: true,
      value: { worker: { state: "unreachable" } },
    })
  })

  it("drops fields the contract does not name", async () => {
    const { service } = setup(async () => ({
      configured: true,
      gateway: { ...ENDPOINT, controlSocket: "/home/x/.devsy/gw.sock" },
      worker: { state: "listening", appliedGeneration: 3, controlSocket: "/x" },
    }))
    expect(JSON.stringify(await service.status())).not.toContain("/x")
  })

  it("reports malformed CLI output as cli-failed", async () => {
    const { service } = setup(async () => ({ nope: true }))
    expect(await service.status()).toMatchObject({
      ok: false,
      code: "cli-failed",
    })
  })

  it("always passes an explicit context and JSON result format", async () => {
    const { service, cli } = setup(async () => ({
      configured: false,
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    await service.status()
    expect(cli.run.mock.calls[0][0]).toEqual([
      "gateway",
      "status",
      "--context=default",
      "--result-format=json",
    ])
  })
})

describe("gateway adapter commands", () => {
  it("parses list, sessions and config views", async () => {
    const { service } = setup(async (args) => {
      if (args[1] === "list")
        return {
          gateway: ENDPOINT,
          grants: [GRANT, { ...GRANT, id: "g-2", state: "strange" }],
          workspaces: null,
        }
      if (args[1] === "sessions")
        return [
          {
            id: "c1",
            grantId: "g-1",
            grantGeneration: 1,
            context: "default",
            workspaceUid: "uid-1",
            fingerprint: "SHA256:abc",
            remoteAddress: "10.0.0.2:5000",
            startedAt: "2026-01-01T00:00:00Z",
            phase: "connected",
          },
        ]
      return {
        grantId: "g-1",
        host: "127.0.0.1",
        port: "22022",
        user: "g-1",
        hostKeyAlias: "devsy-gateway-gw1",
        hostKeyLine: "ssh-ed25519 AAAA",
        hostKeyFingerprint: "SHA256:host",
        clientKeyFingerprint: "SHA256:abc",
        sshConfig: "Host x\n",
        knownHostsLine: "devsy-gateway-gw1 ssh-ed25519 AAAA",
        note: "loopback",
      }
    })
    const list = await service.list()
    expect(list).toMatchObject({ ok: true, value: { workspaces: [] } })
    if (list.ok)
      expect(list.value.grants.map((g) => g.state)).toEqual([
        "active",
        "disabled",
      ])
    const sessions = await service.sessions()
    expect(sessions).toMatchObject({
      ok: true,
      value: [{ id: "c1", phase: "connected" }],
    })
    if (sessions.ok)
      expect(sessions.value[0]).not.toHaveProperty("grantGeneration")
    expect(await service.config({ grantId: "g-1" })).toMatchObject({
      ok: true,
      value: { grantId: "g-1", note: "loopback" },
    })
  })

  it("configures only the fields that are set", async () => {
    const { service, cli } = setup(async () => ENDPOINT)
    expect(
      await service.configure({ listen: "192.168.1.5:22022" }),
    ).toMatchObject({ ok: true })
    expect(cli.run.mock.calls[0][0]).toEqual([
      "gateway",
      "configure",
      "--listen=192.168.1.5:22022",
      "--context=default",
      "--result-format=json",
    ])
    expect(await service.configure({})).toMatchObject({
      ok: false,
      code: "invalid-request",
    })
    expect(cli.run).toHaveBeenCalledTimes(1)
  })

  it("starts and stops", async () => {
    const { service } = setup(async (args) =>
      args[1] === "start"
        ? {
            state: "listening",
            listenAddress: "127.0.0.1:22022",
            appliedGeneration: 3,
          }
        : { stopped: true },
    )
    expect(await service.start()).toMatchObject({
      ok: true,
      value: { state: "listening" },
    })
    expect(await service.stop()).toEqual({ ok: true, value: null })
  })

  it("revokes and disconnects with validated ids", async () => {
    const { service, cli } = setup(async () => ({ ok: true, closed: true }))
    expect(await service.revoke({ grantId: "g-1" })).toEqual({
      ok: true,
      value: null,
    })
    expect(await service.disconnect({ connectionId: "c1" })).toEqual({
      ok: true,
      value: null,
    })
    expect(
      cli.run.mock.calls.map(([args]) => (args as string[]).slice(0, 3)),
    ).toEqual([
      ["gateway", "revoke", "g-1"],
      ["gateway", "disconnect", "c1"],
    ])
  })
})

describe("gateway adapter input validation", () => {
  const bad = [
    "-x",
    "--help",
    "a b",
    "a\nb",
    "a\u0000b",
    "",
    "x".repeat(300),
    5,
    null,
  ]

  it.each(bad)("rejects %j as a grant id without spawning", async (grantId) => {
    const { service, cli } = setup(async () => ({}))
    for (const reply of [
      await service.revoke({ grantId }),
      await service.config({ grantId }),
      await service.disconnect({ connectionId: grantId }),
    ])
      expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
    expect(cli.run).not.toHaveBeenCalled()
  })

  it("rejects bad workspace refs, labels, users and hosts without spawning", async () => {
    const { service, cli } = setup(async () => ({}))
    const good = {
      workspaceId: "app",
      context: "default",
      expectedUid: "uid-1",
      label: "ok",
      key: { kind: "text", text: KEY },
    }
    const cases: Record<string, unknown>[] = [
      { ...good, workspaceId: "--x" },
      { ...good, context: "-c" },
      { ...good, expectedUid: "a\nb" },
      { ...good, label: "-flag" },
      { ...good, label: "bad\u0007" },
      { ...good, label: "l".repeat(200) },
      { ...good, user: "--root" },
      { ...good, key: { kind: "other" } },
      { ...good, key: { kind: "file", pickToken: "unknown" } },
    ]
    for (const request of cases)
      expect(await service.grant(request)).toMatchObject({
        ok: false,
        code: "invalid-request",
        grantSpecific: true,
      })
    expect(await service.configure({ listen: "-bad" })).toMatchObject({
      code: "invalid-request",
    })
    expect(await service.configure({ advertiseHost: "a b" })).toMatchObject({
      code: "invalid-request",
    })
    expect(
      await service.setWorkspaceAccess({
        workspaceId: "app",
        context: "default",
        expectedUid: "uid-1",
        enabled: "yes",
      }),
    ).toMatchObject({ code: "invalid-request" })
    expect(await service.grant(null)).toMatchObject({ code: "invalid-request" })
    expect(cli.run).not.toHaveBeenCalled()
  })

  it("accepts only single-line public keys under 8 KiB", () => {
    expect(validatePublicKeyText(`${KEY}\n`)).toBe(KEY)
    for (const input of [
      "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----",
      `${KEY}\n${KEY}`,
      "",
      "   ",
      "not a key",
      `command="x" ${KEY}`,
      `${KEY}\u0000`,
      `ssh-ed25519 ${"A".repeat(9000)}`,
      42,
    ])
      expect(() => validatePublicKeyText(input)).toThrow()
  })

  it("does not echo a private key in the rejection", async () => {
    const { service } = setup(async () => ({}))
    const secret =
      "-----BEGIN OPENSSH PRIVATE KEY-----\nSUPERSECRET\n-----END OPENSSH PRIVATE KEY-----"
    const reply = await service.grant({
      workspaceId: "app",
      context: "default",
      expectedUid: "uid-1",
      label: "x",
      key: { kind: "text", text: secret },
    })
    expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
    expect(JSON.stringify(reply)).not.toContain("SUPERSECRET")
  })
})

describe("gateway adapter workspace identity", () => {
  const request = (enabled = true, expectedUid = "uid-1") => ({
    workspaceId: "app",
    context: "default",
    expectedUid,
    enabled,
  })

  it("refuses enable and disable when the UID changed", async () => {
    const { service, cli } = setup(router(() => ({}), "uid-other"))
    for (const enabled of [true, false]) {
      const reply = await service.setWorkspaceAccess(request(enabled))
      expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
    }
    expect(
      cli.run.mock.calls.every(
        ([args]) => (args as string[])[0] === "workspace",
      ),
    ).toBe(true)
  })

  it("refuses an unknown workspace", async () => {
    const { service } = setup(async () => [])
    expect(await service.setWorkspaceAccess(request())).toMatchObject({
      ok: false,
      code: "invalid-request",
    })
  })

  it("enables and disables after the UID matches", async () => {
    const { service, cli } = setup(
      router((args) => ({
        context: "default",
        workspaceId: "app",
        workspaceUid: "uid-1",
        enabled: args[1] === "enable",
        appliedBy: "worker",
        appliedGeneration: 4,
        policyGeneration: 4,
      })),
    )
    expect(await service.setWorkspaceAccess(request(true))).toEqual({
      ok: true,
      value: { context: "default", workspaceUid: "uid-1", enabled: true },
    })
    expect(await service.setWorkspaceAccess(request(false))).toMatchObject({
      value: { enabled: false },
    })
    const gateway = cli.run.mock.calls
      .map(([a]) => a as string[])
      .filter((a) => a[0] === "gateway")
    expect(gateway[0]).toEqual([
      "gateway",
      "enable",
      "app",
      "--context=default",
      "--result-format=json",
    ])
    expect(gateway[1][1]).toBe("disable")
  })
})

describe("gateway adapter grant", () => {
  let root: string
  beforeEach(async () => {
    root = await mkdtemp(join(tmpdir(), "gw-test-"))
  })
  afterEach(async () => {
    await rm(root, { recursive: true, force: true })
  })

  const grantRequest = (key: unknown, extra: Record<string, unknown> = {}) => ({
    workspaceId: "app",
    context: "default",
    expectedUid: "uid-1",
    label: "my laptop",
    key,
    ...extra,
  })

  it("passes the key through a private 0600 file and removes it afterwards", async () => {
    let seenPath = ""
    let seenMode = 0
    let seenDirMode = 0
    let seenContent = ""
    const { service, cli } = setup(
      router(async (args) => {
        const flag = args.find((a) => a.startsWith("--public-key-file="))
        seenPath = flag?.slice("--public-key-file=".length) ?? ""
        seenMode = (await stat(seenPath)).mode & 0o777
        seenDirMode = (await stat(join(seenPath, ".."))).mode & 0o777
        seenContent = await readFile(seenPath, "utf8")
        return GRANT
      }),
      { tmpRoot: root },
    )
    const reply = await service.grant(
      grantRequest({ kind: "text", text: KEY }, { user: "vscode" }),
    )
    expect(reply).toMatchObject({ ok: true, value: { id: "g-1" } })
    expect(seenMode).toBe(0o600)
    expect(seenDirMode).toBe(0o700)
    expect(seenContent).toBe(`${KEY}\n`)
    expect(await readdir(root)).toEqual([])
    const args = cli.run.mock.calls
      .map(([a]) => a as string[])
      .find((a) => a[0] === "gateway") as string[]
    expect(args.slice(0, 3)).toEqual(["gateway", "grant", "app"])
    expect(args).toContain("--name=my laptop")
    expect(args).toContain("--user=vscode")
    expect(args).toContain("--context=default")
    expect(args).toContain("--result-format=json")
    expect(JSON.stringify(reply)).not.toContain(root)
  })

  it("removes the key file and hides its path when the CLI fails", async () => {
    const { service } = setup(
      router((args) => {
        const path =
          args.find((a) => a.startsWith("--public-key-file="))?.slice(18) ?? ""
        throw Object.assign(new Error("boom"), {
          cliError: { code: "X", message: `open ${path}: no such user vscode` },
        })
      }),
      { tmpRoot: root },
    )
    const reply = await service.grant(grantRequest({ kind: "text", text: KEY }))
    expect(reply).toMatchObject({
      ok: false,
      code: "cli-failed",
      grantSpecific: true,
    })
    if (!reply.ok) {
      expect(reply.message).toContain("no such user vscode")
      expect(reply.message).not.toContain(root)
    }
    expect(await readdir(root)).toEqual([])
  })

  it("checks the workspace before running the grant", async () => {
    const { service, cli } = setup(
      router(() => GRANT, "uid-2"),
      { tmpRoot: root },
    )
    const reply = await service.grant(grantRequest({ kind: "text", text: KEY }))
    expect(reply).toMatchObject({
      ok: false,
      code: "invalid-request",
      grantSpecific: true,
    })
    expect(
      cli.run.mock.calls.every(([a]) => (a as string[])[0] === "workspace"),
    ).toBe(true)
  })

  describe("picked key files", () => {
    it("resolves a token to file content once and never returns the path", async () => {
      const keyFile = join(root, "id_ed25519.pub")
      await writeFile(keyFile, `${KEY}\n`)
      let content = ""
      const { service } = setup(
        router(async (args) => {
          const p =
            args.find((a) => a.startsWith("--public-key-file="))?.slice(18) ??
            ""
          content = await readFile(p, "utf8")
          return GRANT
        }),
      )
      const pick = service.registerPick(keyFile)
      expect(pick.fileName).toBe("id_ed25519.pub")
      expect(JSON.stringify(pick)).not.toContain(root)
      expect(
        await service.grant(
          grantRequest({ kind: "file", pickToken: pick.pickToken }),
        ),
      ).toMatchObject({ ok: true })
      expect(content).toBe(`${KEY}\n`)
      expect(
        await service.grant(
          grantRequest({ kind: "file", pickToken: pick.pickToken }),
        ),
      ).toMatchObject({
        ok: false,
        code: "invalid-request",
      })
    })

    it("keeps a token usable after a failed grant and drops it once a grant succeeds", async () => {
      const keyFile = join(root, "retry.pub")
      await writeFile(keyFile, `${KEY}\n`)
      let grants = 0
      const { service } = setup(
        router(() => {
          grants += 1
          if (grants === 1) throw new Error("the container user does not exist")
          return GRANT
        }),
      )
      const pick = service.registerPick(keyFile)
      const request = grantRequest({ kind: "file", pickToken: pick.pickToken })

      expect(await service.grant(request)).toMatchObject({
        ok: false,
        grantSpecific: true,
      })
      expect(await service.grant(request)).toMatchObject({ ok: true })
      expect(await service.grant(request)).toMatchObject({
        ok: false,
        code: "invalid-request",
      })
    })

    it("expires tokens", async () => {
      const keyFile = join(root, "k.pub")
      await writeFile(keyFile, KEY)
      let clock = 1_000
      const { service, cli } = setup(
        router(() => GRANT),
        { now: () => clock },
      )
      const pick = service.registerPick(keyFile)
      clock += 6 * 60_000
      expect(
        await service.grant(
          grantRequest({ kind: "file", pickToken: pick.pickToken }),
        ),
      ).toMatchObject({
        ok: false,
        code: "invalid-request",
      })
      expect(cli.run).not.toHaveBeenCalled()
    })

    it("bounds the number of live tokens", async () => {
      const keyFile = join(root, "k.pub")
      await writeFile(keyFile, KEY)
      const { service } = setup(router(() => GRANT))
      const first = service.registerPick(keyFile)
      for (let i = 0; i < 20; i++) service.registerPick(keyFile)
      expect(
        await service.grant(
          grantRequest({ kind: "file", pickToken: first.pickToken }),
        ),
      ).toMatchObject({
        ok: false,
        code: "invalid-request",
      })
    })

    it("rejects a picked private key or oversized file without spawning", async () => {
      const priv = join(root, "id_ed25519")
      await writeFile(
        priv,
        "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRETBODY\n-----END OPENSSH PRIVATE KEY-----\n",
      )
      const big = join(root, "big.pub")
      await writeFile(big, `ssh-ed25519 ${"A".repeat(9000)}`)
      const dir = join(root, "dir")
      await mkdir(dir)
      const { service, cli } = setup(router(() => GRANT))
      for (const path of [priv, big, dir, join(root, "missing")]) {
        const pick = service.registerPick(path)
        const reply = await service.grant(
          grantRequest({ kind: "file", pickToken: pick.pickToken }),
        )
        expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
        expect(JSON.stringify(reply)).not.toContain("SECRETBODY")
        expect(JSON.stringify(reply)).not.toContain(root)
      }
      expect(cli.run).not.toHaveBeenCalled()
    })

    it.skipIf(process.platform === "win32")(
      "rejects a FIFO without waiting for a writer",
      async () => {
        const fifo = join(root, "pipe.pub")
        execFileSync("mkfifo", [fifo])
        const { service, cli } = setup(router(() => GRANT))
        const pick = service.registerPick(fifo)
        const reply = await Promise.race([
          service.grant(
            grantRequest({ kind: "file", pickToken: pick.pickToken }),
          ),
          new Promise<"blocked">((resolve) =>
            setTimeout(() => resolve("blocked"), 3000),
          ),
        ])
        expect(reply).toMatchObject({ ok: false, code: "invalid-request" })
        expect(cli.run).not.toHaveBeenCalled()
      },
    )
  })
})

describe("gateway adapter failures", () => {
  it("uses the CLI message and flags grant-specific failures", async () => {
    const run: Run = async () => {
      throw Object.assign(new Error("exit 1"), {
        cliError: { code: "X", message: 'grant "g-9" not found or revoked' },
      })
    }
    const { service } = setup(run)
    expect(await service.config({ grantId: "g-9" })).toEqual({
      ok: false,
      code: "cli-failed",
      message: 'grant "g-9" not found or revoked',
      grantSpecific: true,
    })
    expect(await service.revoke({ grantId: "g-9" })).toMatchObject({
      grantSpecific: true,
    })
    const status = await service.status()
    expect(status).toMatchObject({ ok: false, code: "cli-failed" })
    expect(status).not.toHaveProperty("grantSpecific")
  })

  it("passes a bounded output size and a timeout signal to the CLI", async () => {
    const { service, cli } = setup(async () => ({
      configured: false,
      worker: { state: "stopped", appliedGeneration: 0 },
    }))
    await service.status()
    const options = cli.run.mock.calls[0][1] as {
      maxBuffer: number
      signal: AbortSignal
    }
    expect(options.maxBuffer).toBeLessThanOrEqual(1024 * 1024)
    expect(options.signal).toBeInstanceOf(AbortSignal)
  })

  it("kills the child and reports a timeout when the signal fires", async () => {
    const timeout = new AbortController()
    vi.spyOn(AbortSignal, "timeout").mockReturnValue(timeout.signal)
    try {
      const { service } = setup(
        (_args, options) =>
          new Promise((_resolve, reject) => {
            options?.signal?.addEventListener("abort", () =>
              reject(new Error("The operation was aborted")),
            )
          }),
      )
      const pending = service.status()
      timeout.abort()
      expect(await pending).toMatchObject({
        ok: false,
        code: "cli-failed",
        message: expect.stringContaining("timed out"),
      })
    } finally {
      vi.restoreAllMocks()
    }
  })

  it("maps an output overflow to a short message", async () => {
    const { service } = setup(async () => {
      throw new Error("stdout maxBuffer length exceeded")
    })
    expect(await service.list()).toMatchObject({
      ok: false,
      message: "The gateway command produced too much output.",
    })
  })
})

describe("gateway service contract", () => {
  it("is exposed as a GatewayService", () => {
    const service: GatewayService = createGatewayService({
      cli: { run: vi.fn() },
      currentContext: () => "default",
    })
    expect(Object.keys(service).sort()).toEqual(
      [
        "config",
        "configure",
        "disconnect",
        "grant",
        "list",
        "registerPick",
        "revoke",
        "sessions",
        "setWorkspaceAccess",
        "start",
        "status",
        "stop",
      ].sort(),
    )
  })
})
