import { createHash, generateKeyPairSync } from "node:crypto"
import {
  existsSync,
  mkdtempSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs"
import { createRequire } from "node:module"
import { tmpdir } from "node:os"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

// These specs run the whole chain: renderer, preload, the real gateway IPC
// handlers (trusted sender check), the real CLI adapter and the mock devsy
// binary. The mock keeps its gateway policy and worker in a JSON file, so the
// spec seeds and edits that file instead of replacing anything in the app.
// The one stub is dialog.showOpenDialog, because no one can click a native
// file picker.

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..")
const { withFileLock } = createRequire(import.meta.url)(
  "./fixtures/mock-task-state.cjs",
) as { withFileLock: (lockPath: string, update: () => void) => void }

const LISTEN = "192.168.1.20:22022"
const HOST_FINGERPRINT = "SHA256:e2eHostKeyFingerprintMock"

// The mock file schema is documented in fixtures/mock-devsy.cjs.
interface MockGrant {
  id: string
  label: string
  context: string
  workspaceId: string
  workspaceUid: string
  user: string
  fingerprint?: string
}

interface MockState {
  configured?: boolean
  gateway?: { enabled?: boolean; listenAddress?: string }
  worker?: { state: string; listenAddress?: string; error?: string } | null
  persistedBindFailed?: string
  bindFailure?: string
  workspaces?: Array<{
    context: string
    workspaceUid: string
    enabled: boolean
  }>
  grants?: MockGrant[]
  connections?: Array<{
    id: string
    grantId: string
    context: string
    workspaceUid: string
    remoteAddress: string
  }>
  failNext?: Array<{ command: string; message: string }>
  delayNext?: Array<{ command: string; ms: number }>
}

interface Harness {
  app: ElectronApplication
  page: Page
  dir: string
  stateFile: string
  logFile: string
}

/** A worker that listens, with the saved choice on. */
function running(listenAddress = LISTEN): MockState {
  return {
    configured: true,
    gateway: { enabled: true, listenAddress },
    worker: { state: "listening", listenAddress },
  }
}

const SEED_GRANT: MockGrant = {
  id: "g-seed-1",
  label: "laptop",
  context: "default",
  workspaceId: "test-workspace",
  workspaceUid: "ws-001",
  user: "vscode",
}

const ENABLED_TEST_WORKSPACE = {
  context: "default",
  workspaceUid: "ws-001",
  enabled: true,
}

function connection(id: string, grantId: string, uid: string, addr: string) {
  return {
    id,
    grantId,
    context: "default",
    workspaceUid: uid,
    remoteAddress: addr,
  }
}

type FilePaths = Pick<Harness, "stateFile" | "logFile">

/** Edits the mock file under the lock the mock takes, so writes never tear. */
function patchState(h: FilePaths, edit: (s: MockState) => void) {
  withFileLock(`${h.stateFile}.lock`, () => {
    let current: MockState = {}
    try {
      current = JSON.parse(readFileSync(h.stateFile, "utf8")) as MockState
    } catch {
      // No file yet: start from an empty seed.
    }
    edit(current)
    const tmp = `${h.stateFile}.spec.tmp`
    writeFileSync(tmp, JSON.stringify(current), "utf8")
    renameSync(tmp, h.stateFile)
  })
}

function readState(h: FilePaths): MockState {
  return JSON.parse(readFileSync(h.stateFile, "utf8")) as MockState
}

interface Call {
  verb: string
  args: string[]
  /** Only on the extra lines the mock writes around a delayed answer. */
  event?: "captured" | "released"
}

function logLines(h: FilePaths): Call[] {
  if (!existsSync(h.logFile)) return []
  return readFileSync(h.logFile, "utf8")
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line) as Call)
}

/** Every gateway CLI invocation so far, in order. */
const calls = (h: FilePaths) => logLines(h).filter((c) => !c.event)

const delayEvents = (h: FilePaths, event: Call["event"]) =>
  logLines(h).filter((c) => c.event === event).length

const verbs = (h: FilePaths) => calls(h).map((c) => c.verb)

const MUTATIONS = [
  "configure",
  "start",
  "stop",
  "grant",
  "enable",
  "disable",
  "revoke",
  "disconnect",
]

async function open(seed: MockState = {}): Promise<Harness> {
  resetMockState()
  const dir = mkdtempSync(join(tmpdir(), "devsy-gateway-e2e-"))
  const files = {
    stateFile: join(dir, "gateway-state.json"),
    logFile: join(dir, "gateway-calls.log"),
  }
  // launchApp passes process.env to the app, and the mock inherits it.
  process.env.DEVSY_MOCK_GATEWAY_STATE = files.stateFile
  process.env.DEVSY_MOCK_GATEWAY_LOG = files.logFile
  try {
    patchState(files, (s) => Object.assign(s, seed))
    const { app, page } = await launchApp()
    return { app, page, dir, ...files }
  } catch (error) {
    cleanupFiles(dir)
    throw error
  }
}

function cleanupFiles(dir: string) {
  delete process.env.DEVSY_MOCK_GATEWAY_STATE
  delete process.env.DEVSY_MOCK_GATEWAY_LOG
  rmSync(dir, { recursive: true, force: true })
}

// The app stops first so it never sees its files vanish.
async function close(h: Harness) {
  try {
    await h.app.close()
  } finally {
    cleanupFiles(h.dir)
  }
}

/** A syntactically valid ed25519 public key line. The private half is dropped. */
function publicKey(comment: string): { line: string; fingerprint: string } {
  const der = generateKeyPairSync("ed25519").publicKey.export({
    type: "spki",
    format: "der",
  })
  const type = Buffer.from("ssh-ed25519")
  const u32 = (n: number) => {
    const b = Buffer.alloc(4)
    b.writeUInt32BE(n)
    return b
  }
  const blob = Buffer.concat([
    u32(type.length),
    type,
    u32(32),
    der.subarray(der.length - 32),
  ])
  const digest = createHash("sha256").update(blob).digest("base64")
  return {
    line: `ssh-ed25519 ${blob.toString("base64")} ${comment}`,
    fingerprint: `SHA256:${digest.replace(/=+$/, "")}`,
  }
}

async function goSettings(page: Page) {
  await page.click('[data-sidebar="sidebar"] a[href="#/settings"]')
  await page.click(
    'nav[aria-label="Settings"] a[href="#/settings?section=remote-access"]',
  )
  await expect(page.locator("#remote-access")).toBeVisible()
}

async function goWorkspace(page: Page, id: string) {
  await page.evaluate((target) => {
    window.location.hash = `#/workspaces/${target}?tab=details`
  }, id)
  await expect(page.getByTestId("expose-remotely")).toBeVisible()
}

function exposeSwitch(page: Page) {
  return page.getByRole("switch", { name: "Expose remotely" })
}

interface Reply {
  ok: boolean
  code?: string
  message?: string
  grantSpecific?: boolean
}

/** Sends a gateway request through the preload bridge, like the renderer does. */
async function invoke(
  page: Page,
  channel: string,
  args?: Record<string, unknown>,
): Promise<Reply> {
  return page.evaluate(
    ([c, a]) =>
      (
        window as unknown as {
          electronAPI: {
            invoke: (c: string, a?: Record<string, unknown>) => Promise<Reply>
          }
        }
      ).electronAPI.invoke(c as string, a as Record<string, unknown>),
    [channel, args] as const,
  )
}

/** Replaces the native open dialog with one that returns this file. */
async function stubOpenDialog(app: ElectronApplication, filePath: string) {
  await app.evaluate(({ dialog }, path) => {
    ;(dialog as { showOpenDialog: unknown }).showOpenDialog = async () => ({
      canceled: false,
      filePaths: [path],
    })
  }, filePath)
}

test.describe("Remote access settings", () => {
  test("is disabled by default and does not claim a listener", async () => {
    const h = await open()
    try {
      await goSettings(h.page)
      const section = h.page.locator("#remote-access")
      await expect(section.getByTestId("gateway-worker-state")).toHaveText(
        "Disabled",
      )
      await expect(section.getByText("Nothing is listening")).toBeVisible()
      await expect(section.getByRole("button", { name: "Stop" })).toBeDisabled()
      await expect(section.getByText("1024-65535, not 2222")).toBeVisible()
      expect(verbs(h)).toContain("status")
    } finally {
      await close(h)
    }
  })

  test("shows the real worker state, including bind failed with its error", async () => {
    const h = await open({
      bindFailure: "listen tcp 127.0.0.1:22022: address already in use",
    })
    try {
      await goSettings(h.page)
      const section = h.page.locator("#remote-access")
      await section.getByRole("button", { name: "Start" }).click()
      await expect(section.getByTestId("gateway-worker-state")).toHaveText(
        "Bind failed",
      )
      await expect(section.getByTestId("gateway-worker-error")).toContainText(
        "address already in use",
      )
      expect(verbs(h)).toContain("start")

      // Each state the worker can report, edited under the running app.
      for (const [worker, label] of [
        [null, "Stopped"],
        [{ state: "unreachable", error: "does not answer" }, "Unreachable"],
        [{ state: "starting" }, "Starting"],
      ] as const) {
        patchState(h, (s) => {
          s.worker = worker
          s.persistedBindFailed = ""
        })
        await expect(section.getByTestId("gateway-worker-state")).toHaveText(
          label,
          { timeout: 8000 },
        )
      }
    } finally {
      await close(h)
    }
  })

  test("says loopback is this machine only and shows the host key fingerprint", async () => {
    const h = await open(running("127.0.0.1:22022"))
    try {
      await goSettings(h.page)
      const section = h.page.locator("#remote-access")
      await expect(section.getByTestId("gateway-worker-state")).toHaveText(
        "Listening",
      )
      await expect(section.getByTestId("gateway-loopback-note")).toContainText(
        "this machine only",
      )
      await expect(section.getByTestId("gateway-host-fingerprint")).toHaveText(
        HOST_FINGERPRINT,
      )
    } finally {
      await close(h)
    }
  })

  test("saves only on Save, keeps pending values on error and warns while listening", async () => {
    const h = await open(running("127.0.0.1:22022"))
    try {
      await goSettings(h.page)
      const section = h.page.locator("#remote-access")
      const listen = section.getByLabel("Listener address")
      const host = section.getByLabel("Advertised host")
      await listen.fill("192.168.1.20:22022")
      await host.fill("devbox.example.net")
      await expect(
        section.getByTestId("gateway-interrupt-warning"),
      ).toContainText("interrupt acceptance and disconnect active sessions")
      expect(verbs(h)).not.toContain("configure")

      patchState(h, (s) => {
        s.failNext = [
          {
            command: "configure",
            message:
              "listen tcp 192.168.1.20:22022: bind: cannot assign requested address",
          },
        ]
      })
      await section.getByRole("button", { name: "Save" }).click()
      await expect(section.getByTestId("gateway-save-error")).toContainText(
        "cannot assign requested address",
      )
      await expect(listen).toHaveValue("192.168.1.20:22022")
      await expect(host).toHaveValue("devbox.example.net")

      // A later poll must not wipe the pending values either.
      await h.page.waitForTimeout(3500)
      await expect(listen).toHaveValue("192.168.1.20:22022")

      await section.getByRole("button", { name: "Save" }).click()
      await expect(section.getByTestId("gateway-save-error")).toHaveCount(0)
      await expect(listen).toHaveValue("192.168.1.20:22022")
      await expect(section.getByRole("button", { name: "Save" })).toBeDisabled()

      const configure = calls(h).filter((c) => c.verb === "configure")
      expect(configure).toHaveLength(2)
      expect(configure[1].args).toEqual(
        expect.arrayContaining([
          "--listen=192.168.1.20:22022",
          "--advertise-host=devbox.example.net",
          "--context=default",
          "--result-format=json",
        ]),
      )
      expect(readState(h).gateway?.listenAddress).toBe("192.168.1.20:22022")
    } finally {
      await close(h)
    }
  })

  test("blocks port 2222 in the form and in the CLI", async () => {
    const h = await open()
    try {
      await goSettings(h.page)
      const section = h.page.locator("#remote-access")
      await section.getByLabel("Listener address").fill("10.0.0.5:2222")
      await expect(section.getByTestId("gateway-listen-invalid")).toBeVisible()
      await expect(section.getByRole("button", { name: "Save" })).toBeDisabled()
      expect(verbs(h)).not.toContain("configure")

      // Past the form, the CLI still refuses and its message comes back.
      const reply = await invoke(h.page, "gateway_configure", {
        listen: "10.0.0.5:2222",
      })
      expect(reply.ok).toBe(false)
      expect(reply.message).toContain("2222")
    } finally {
      await close(h)
    }
  })
})

test.describe("Expose remotely", () => {
  test("starts off and disabled, with the reason, until a listener and a grant exist", async () => {
    const h = await open()
    try {
      await goWorkspace(h.page, "test-workspace")
      await expect(exposeSwitch(h.page)).toHaveAttribute(
        "aria-checked",
        "false",
      )
      await expect(exposeSwitch(h.page)).toBeDisabled()
      await expect(h.page.getByTestId("expose-block-reason")).toContainText(
        "Set a listener address",
      )
    } finally {
      await close(h)
    }
  })

  test("adds a key: refuses root, shows a grant error inline, then succeeds and clears the key", async () => {
    const h = await open(running())
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      await expect(expose.getByText("No keys yet.")).toBeVisible()
      await expect(page.getByTestId("expose-block-reason")).toContainText(
        "Add a key grant first",
      )

      const key = publicKey("laptop")
      await expose.getByLabel("Key name").fill("laptop")
      await expose.getByLabel("Public key").fill(key.line)

      await expose.getByLabel("Container user").fill("root")
      await expect(expose.getByTestId("gateway-user-invalid")).toContainText(
        "non-root",
      )
      await expect(
        expose.getByRole("button", { name: "Add key access" }),
      ).toBeDisabled()

      // Past the form, the CLI refuses root too, as a grant-specific error.
      const refused = await invoke(page, "gateway_grant", {
        workspaceId: "test-workspace",
        context: "default",
        expectedUid: "ws-001",
        label: "laptop",
        user: "root",
        key: { kind: "text", text: key.line },
      })
      expect(refused).toMatchObject({
        ok: false,
        code: "cli-failed",
        grantSpecific: true,
      })
      expect(refused.message).toContain("root")
      expect(readState(h).grants ?? []).toHaveLength(0)

      await expose.getByLabel("Container user").fill("ghost")
      await expose.getByRole("button", { name: "Add key access" }).click()
      await expect(expose.getByTestId("gateway-grant-error")).toContainText(
        'user "ghost" does not exist',
      )
      await expect(expose.getByLabel("Public key")).toHaveValue(key.line)

      await expose.getByLabel("Container user").fill("dev")
      await expose.getByRole("button", { name: "Add key access" }).click()
      await expect(expose.getByTestId("gateway-grant")).toContainText("laptop")
      await expect(expose.getByTestId("gateway-grant")).toContainText("dev")
      await expect(expose.getByLabel("Public key")).toHaveValue("")
      await expect(exposeSwitch(page)).toBeEnabled({ timeout: 8000 })

      // The adapter wrote the key to a private temp file and removed it.
      const grantCall = calls(h)
        .filter((c) => c.verb === "grant")
        .at(-1)
      const keyArg = grantCall?.args.find((a) =>
        a.startsWith("--public-key-file="),
      )
      expect(grantCall?.args).toEqual(
        expect.arrayContaining([
          "test-workspace",
          "--name=laptop",
          "--user=dev",
          "--context=default",
        ]),
      )
      expect(keyArg).toBeTruthy()
      expect(existsSync(keyArg?.split("=")[1] ?? "")).toBe(false)
      expect(readState(h).grants?.[0]?.fingerprint).toBe(key.fingerprint)
    } finally {
      await close(h)
    }
  })

  test("adds a key from the file picker using a token only", async () => {
    const h = await open(running())
    try {
      const { page } = h
      const key = publicKey("from-file")
      const keyFile = join(h.dir, "id_e2e.pub")
      writeFileSync(keyFile, `${key.line}\n`, { mode: 0o600 })
      await stubOpenDialog(h.app, keyFile)

      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      await expose.getByLabel("Key name").fill("from-file")
      await expose.getByRole("button", { name: "Choose key file" }).click()
      await expect(expose.getByText("id_e2e.pub")).toBeVisible()
      await expose.getByRole("button", { name: "Add key access" }).click()
      await expect(expose.getByTestId("gateway-grant")).toContainText(
        "from-file",
      )
      expect(readState(h).grants?.[0]?.fingerprint).toBe(key.fingerprint)

      // The renderer only ever holds a token. A made-up one is refused.
      const forged = await invoke(page, "gateway_grant", {
        workspaceId: "test-workspace",
        context: "default",
        expectedUid: "ws-001",
        label: "again",
        key: { kind: "file", pickToken: "not-a-real-token" },
      })
      expect(forged.ok).toBe(false)
      expect(forged.message).toContain("Choose it again")
    } finally {
      await close(h)
    }
  })

  test("turns on, shows the SSH config and connections, then turns off", async () => {
    const h = await open({
      ...running(),
      grants: [SEED_GRANT],
      connections: [
        connection("c-1", SEED_GRANT.id, "ws-001", "203.0.113.9:50000"),
        connection("c-other", "g-elsewhere", "ws-002", "198.51.100.7:1"),
      ],
    })
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      await expect(exposeSwitch(page)).toBeEnabled()
      await exposeSwitch(page).click()
      await expect(exposeSwitch(page)).toHaveAttribute("aria-checked", "true")
      await expect(expose.getByTestId("gateway-grant-state")).toHaveText(
        "Active",
        { timeout: 8000 },
      )

      await expose
        .getByRole("button", { name: /Show SSH config for laptop/ })
        .click()
      await expect(expose.getByTestId("gateway-ssh-config")).toContainText(
        "Port 22022",
      )
      await expect(expose.getByTestId("gateway-known-hosts")).toContainText(
        "ssh-ed25519",
      )
      await expect(expose.getByTestId("gateway-client-config")).toContainText(
        "existing container if it is stopped",
      )

      await expect(expose.getByTestId("gateway-connection")).toHaveCount(1)
      await expect(expose).not.toContainText("198.51.100.7")
      await expect(expose).toContainText(
        "Processes already started in the container keep running",
      )

      await exposeSwitch(page).click()
      await expect(exposeSwitch(page)).toHaveAttribute("aria-checked", "false")
      await expect(expose.getByText(/Active access was closed/)).toBeVisible()
      await expect(expose.getByTestId("gateway-connection")).toHaveCount(0, {
        timeout: 8000,
      })

      const access = calls(h).filter(
        (c) => c.verb === "enable" || c.verb === "disable",
      )
      expect(access.map((c) => c.verb)).toEqual(["enable", "disable"])
      expect(access[0].args).toEqual(
        expect.arrayContaining(["test-workspace", "--context=default"]),
      )
    } finally {
      await close(h)
    }
  })

  test("disconnects one connection without revoking the key", async () => {
    const h = await open({
      ...running(),
      grants: [SEED_GRANT],
      workspaces: [ENABLED_TEST_WORKSPACE],
      connections: [
        connection("c-1", SEED_GRANT.id, "ws-001", "203.0.113.9:50000"),
      ],
    })
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      await expose
        .getByRole("button", { name: /Disconnect 203.0.113.9:50000/ })
        .click()
      await expect(expose.getByTestId("gateway-connection")).toHaveCount(0)
      await expect(expose.getByTestId("gateway-grant-state")).toHaveText(
        "Active",
      )
      expect(calls(h).find((c) => c.verb === "disconnect")?.args).toContain(
        "c-1",
      )
      expect(verbs(h)).not.toContain("revoke")
    } finally {
      await close(h)
    }
  })

  test("revokes a key only after a keyboard-operable confirmation", async () => {
    const h = await open({
      ...running(),
      grants: [SEED_GRANT],
      workspaces: [ENABLED_TEST_WORKSPACE],
    })
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      const trigger = expose.getByRole("button", {
        name: /Revoke key access for laptop/,
      })
      await trigger.focus()
      await page.keyboard.press("Enter")
      const dialog = page.getByRole("dialog")
      await expect(dialog).toContainText("keep running")

      // Escape cancels and leaves the grant alone.
      await page.keyboard.press("Escape")
      await expect(dialog).toHaveCount(0)
      await expect(expose.getByTestId("gateway-grant-state")).toHaveText(
        "Active",
      )
      expect(verbs(h)).not.toContain("revoke")

      await trigger.focus()
      await page.keyboard.press("Enter")
      await dialog.getByRole("button", { name: "Revoke", exact: true }).focus()
      await page.keyboard.press("Enter")
      await expect(expose.getByTestId("gateway-grant-state")).toHaveText(
        "Revoked",
      )
      await expect(
        expose.getByRole("button", { name: /Revoke key access/ }),
      ).toHaveCount(0)
      expect(calls(h).find((c) => c.verb === "revoke")?.args).toContain(
        SEED_GRANT.id,
      )
    } finally {
      await close(h)
    }
  })

  test("drops a stale result after switching workspace", async () => {
    const h = await open({
      ...running(),
      grants: [
        SEED_GRANT,
        {
          ...SEED_GRANT,
          id: "g-seed-2",
          label: "old-box",
          workspaceId: "dev-env",
          workspaceUid: "ws-002",
        },
      ],
      workspaces: [ENABLED_TEST_WORKSPACE],
    })
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      await expect(
        page.getByTestId("expose-remotely").getByTestId("gateway-grant"),
      ).toContainText("laptop")
      // The next list read answers late and carries the state it read now.
      patchState(h, (s) => {
        s.delayNext = [{ command: "list", ms: 2500 }]
      })
      // Only this workspace's reader can have sent it: nothing else is open.
      await expect.poll(() => delayEvents(h, "captured")).toBe(1)
      patchState(h, (s) => {
        const moved = s.grants?.find((g) => g.id === "g-seed-2")
        if (moved) moved.label = "fresh-box"
      })
      await goWorkspace(page, "dev-env")
      const expose = page.getByTestId("expose-remotely")
      await expect(expose.getByTestId("gateway-grant")).toContainText(
        "fresh-box",
      )
      await expect.poll(() => delayEvents(h, "released")).toBe(1)
      // Let the app handle the late answer, then check it was not applied.
      await page.waitForTimeout(500)
      await expect(expose.getByTestId("gateway-grant")).toHaveCount(1)
      await expect(expose).toContainText("fresh-box")
      await expect(expose).not.toContainText("old-box")
      await expect(expose).not.toContainText("laptop")
      await expect(exposeSwitch(page)).toHaveAttribute("aria-checked", "false")
      expect(readState(h).delayNext).toEqual([])
    } finally {
      await close(h)
    }
  })

  test("shows the grant and the toggle when no worker runs and sessions fails", async () => {
    const h = await open({
      configured: true,
      gateway: { enabled: true, listenAddress: LISTEN },
      worker: null,
      grants: [SEED_GRANT],
      workspaces: [ENABLED_TEST_WORKSPACE],
    })
    try {
      const { page } = h
      // The real CLI exits non-zero here. The adapter reports its message.
      const sessions = await invoke(page, "gateway_sessions")
      expect(sessions.ok).toBe(false)
      expect(sessions.message).toContain("the gateway is not running")

      await goWorkspace(page, "test-workspace")
      const expose = page.getByTestId("expose-remotely")
      await expect(expose.getByTestId("gateway-grant")).toContainText("laptop")
      await expect(exposeSwitch(page)).toBeEnabled()
      await expect(exposeSwitch(page)).toHaveAttribute("aria-checked", "true")
      await expect(expose.getByTestId("gateway-connection")).toHaveCount(0)
    } finally {
      await close(h)
    }
  })

  test("recovers when sessions fails after status said the worker was listening", async () => {
    const h = await open({
      ...running(),
      grants: [SEED_GRANT],
      workspaces: [ENABLED_TEST_WORKSPACE],
      failNext: [
        {
          command: "sessions",
          message: "the gateway is not running: dial unix gateway.sock",
        },
      ],
    })
    try {
      const expose = h.page.getByTestId("expose-remotely")
      await goWorkspace(h.page, "test-workspace")
      await expect(expose.getByTestId("gateway-grant")).toContainText(
        "laptop",
        { timeout: 15000 },
      )
      await expect(exposeSwitch(h.page)).toBeEnabled()
    } finally {
      await close(h)
    }
  })

  test("leaving the page cancels only its reader and never stops the worker", async () => {
    const h = await open({
      ...running(),
      grants: [SEED_GRANT],
      workspaces: [ENABLED_TEST_WORKSPACE],
    })
    try {
      const { page } = h
      await goWorkspace(page, "test-workspace")
      await expect(page.getByTestId("gateway-grant")).toBeVisible()
      await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
      await expect(page.getByTestId("expose-remotely")).toHaveCount(0)
      // Let a request that was already in flight finish and log.
      await page.waitForTimeout(1000)
      const before = calls(h).length
      await page.waitForTimeout(4000)
      const after = calls(h)
      // No reads after leaving, and no mutation at any point.
      expect(after.length).toBe(before)
      for (const mutation of MUTATIONS) {
        expect(after.map((c) => c.verb)).not.toContain(mutation)
      }
      expect(readState(h).worker?.state).toBe("listening")
    } finally {
      await close(h)
    }
  })
})

test.describe("Gateway IPC trust", () => {
  test("refuses a sender that is not the main window and never reaches the CLI", async () => {
    const h = await open(running())
    try {
      await goSettings(h.page)
      await expect(h.page.getByTestId("gateway-worker-state")).toHaveText(
        "Listening",
      )
      // Leave the only pages that poll the gateway, so a call in the log after
      // this point can only come from the requests below.
      await h.page.evaluate(() => {
        window.location.hash = "#/"
      })
      await expect(h.page.locator("#remote-access")).toHaveCount(0)
      // The mock logs when its process starts, so a read begun just before we
      // left can still land. Wait until the log stops growing.
      let before = -1
      while (before !== calls(h).length) {
        before = calls(h).length
        await h.page.waitForTimeout(500)
      }

      // A second window with the same preload is a real renderer, but it is
      // not the main application window.
      const preload = resolve(ROOT, "dist/preload/index.js")
      const replies = await h.app.evaluate(
        async ({ BrowserWindow }, preloadPath) => {
          const win = new BrowserWindow({
            show: false,
            webPreferences: { preload: preloadPath },
          })
          try {
            await win.loadURL("data:text/html,<title>other</title>")
            const ask = (channel: string) =>
              win.webContents.executeJavaScript(
                `window.electronAPI.invoke(${JSON.stringify(channel)})`,
              )
            return {
              status: await ask("gateway_status"),
              stop: await ask("gateway_stop"),
              pick: await ask("gateway_pick_public_key"),
            }
          } finally {
            win.destroy()
          }
        },
        preload,
      )

      for (const reply of Object.values(replies)) {
        expect(reply).toMatchObject({ ok: false, code: "untrusted-sender" })
      }
      // Refused requests spawned nothing, not even a read.
      expect(calls(h).length).toBe(before)
      expect(readState(h).worker?.state).toBe("listening")
      // Control: the real window is trusted and its request does reach the CLI.
      expect((await invoke(h.page, "gateway_status")).ok).toBe(true)
      expect(calls(h).length).toBe(before + 1)
    } finally {
      await close(h)
    }
  })
})
