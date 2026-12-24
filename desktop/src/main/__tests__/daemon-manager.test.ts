// @vitest-environment node
import { spawn } from "node:child_process"
import { afterEach, describe, expect, it, vi } from "vitest"
import { DaemonManager } from "../daemon-manager.js"

const health = vi.hoisted(() => vi.fn())

vi.mock("node:child_process", () => ({ spawn: vi.fn() }))
vi.mock("../daemon-client.js", () => ({
  DaemonClient: class {
    health = health
  },
}))

const fakeChild = () => ({
  kill: vi.fn(),
  unref: vi.fn(),
  once: vi.fn(),
  on: vi.fn(),
})

function spawnedEnv(): NodeJS.ProcessEnv {
  vi.mocked(spawn).mockReturnValue(fakeChild() as never)
  const manager = new DaemonManager("/bundle/devsy")
  ;(manager as unknown as { spawnDaemon(): void }).spawnDaemon()
  const options = vi.mocked(spawn).mock.calls[0]?.[2] as {
    env: NodeJS.ProcessEnv
  }
  return options.env
}

describe("DaemonManager", () => {
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.mocked(spawn).mockReset()
    health.mockReset()
    vi.useRealTimers()
  })

  it("starts the daemon with no telemetry identifier when opted out", () => {
    vi.stubEnv("DEVSY_TELEMETRY_DISTINCT_ID", "inherited-id")
    vi.stubEnv("DO_NOT_TRACK", "1")
    const env = spawnedEnv()
    expect("DEVSY_TELEMETRY_DISTINCT_ID" in env).toBe(false)
    expect(env.DO_NOT_TRACK).toBe("1")
  })

  it("leaves the environment alone when telemetry is on", () => {
    vi.stubEnv("DEVSY_TELEMETRY_DISTINCT_ID", "inherited-id")
    vi.stubEnv("DO_NOT_TRACK", undefined)
    vi.stubEnv("DEVSY_DISABLE_TELEMETRY", undefined)
    expect(spawnedEnv().DEVSY_TELEMETRY_DISTINCT_ID).toBe("inherited-id")
  })

  it("stops the daemon it started", async () => {
    vi.useFakeTimers()
    const child = fakeChild()
    vi.mocked(spawn).mockReturnValue(child as never)
    health.mockResolvedValueOnce(false).mockResolvedValue(true)
    const manager = new DaemonManager("/bundle/devsy")

    const started = manager.start()
    await vi.advanceTimersByTimeAsync(2000)
    await started
    manager.stop()

    expect(child.kill).toHaveBeenCalledExactlyOnceWith("SIGTERM")
  })

  it("leaves a daemon that was already running", async () => {
    health.mockResolvedValue(true)
    const manager = new DaemonManager("/bundle/devsy")

    await manager.start()
    manager.stop()

    expect(spawn).not.toHaveBeenCalled()
  })

  it("does not spawn again once stopped", async () => {
    vi.useFakeTimers()
    vi.mocked(spawn).mockImplementation(() => fakeChild() as never)
    health.mockResolvedValue(false)
    const manager = new DaemonManager("/bundle/devsy")

    const started = manager.start()
    await vi.advanceTimersByTimeAsync(0)
    manager.stop()
    await vi.advanceTimersByTimeAsync(10_000)
    await started

    expect(spawn).toHaveBeenCalledOnce()
  })
})
