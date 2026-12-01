// @vitest-environment node
import { spawn } from "node:child_process"
import { afterEach, describe, expect, it, vi } from "vitest"
import { DaemonManager } from "../daemon-manager.js"

vi.mock("node:child_process", () => ({
  spawn: vi.fn(() => ({ unref: vi.fn() })),
}))

function spawnedEnv(): NodeJS.ProcessEnv {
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
    vi.mocked(spawn).mockClear()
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
})
