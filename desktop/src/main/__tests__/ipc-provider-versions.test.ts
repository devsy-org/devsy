// @vitest-environment node
import { join } from "node:path"
import { pathToFileURL } from "node:url"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { registerIpcHandlers } from "../ipc.js"
import { ProviderJobs } from "../provider-jobs.js"
import { DaemonState } from "../state.js"

const handlers = new Map<string, (...args: unknown[]) => unknown>()
let trustedEvent: unknown

vi.mock("electron", () => ({
  app: {
    getPath: () => "/tmp",
    getAppPath: () => "/tmp",
    getVersion: () => "0.0.0",
  },
  dialog: {},
  ipcMain: {
    handle: (channel: string, fn: (...args: unknown[]) => unknown) => {
      handlers.set(channel, fn)
    },
    on: () => undefined,
  },
}))

vi.mock("../analytics.js", () => ({
  publicProviderName: (name?: string) => name,
  rendererEvent: () => null,
  trackEvent: () => undefined,
}))

function setup() {
  const cli = {
    setUnlockHandler: vi.fn(),
    run: vi.fn(async (_args: string[]) => [{ tag: "v1.0.0", current: true }]),
    runRaw: vi.fn(async () => ""),
    runStreaming: vi.fn(),
  }
  const mainFrame = {
    url: pathToFileURL(join(__dirname, "../../renderer/index.html")).href,
    isDestroyed: () => false,
  }
  const webContents = { send: vi.fn(), mainFrame, isDestroyed: () => false }
  const win = { webContents, isDestroyed: () => false }
  trustedEvent = { sender: webContents, senderFrame: mainFrame }
  registerIpcHandlers({
    cli,
    state: new DaemonState(),
    providerJobs: new ProviderJobs(),
    getMainWindow: () => win,
  } as never)
  return { cli }
}

describe("provider_list_versions IPC", () => {
  beforeEach(() => handlers.clear())

  it("does not pass the removed --json flag to provider versions", async () => {
    const { cli } = setup()
    const handler = handlers.get("provider_list_versions")
    if (!handler) throw new Error("provider_list_versions not registered")

    await handler(trustedEvent, { name: "docker", noCache: true })

    expect(cli.run).toHaveBeenCalledWith([
      "provider",
      "versions",
      "docker",
      "--no-cache",
    ])
    const args = cli.run.mock.calls[0][0]
    expect(args).not.toContain("--json")
  })
})
