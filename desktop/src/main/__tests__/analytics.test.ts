import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

const capture = vi.fn()
const postHogCtor = vi.fn()

vi.mock("posthog-node", () => ({
  PostHog: class {
    constructor(...args: unknown[]) {
      postHogCtor(...args)
    }
    capture = capture
    shutdown = vi.fn().mockResolvedValue(undefined)
  },
}))
vi.mock("electron", () => ({ app: { getVersion: () => "1.2.3" } }))
vi.mock("../logging.js", () => ({ mainLog: { warn: vi.fn() } }))
vi.mock("../machine-id.js", () => ({ machineIdSync: () => "machine-id" }))

const OPT_OUT_VARS = ["DEVSY_DISABLE_TELEMETRY", "DO_NOT_TRACK"] as const

async function loadAnalytics() {
  vi.resetModules()
  vi.stubGlobal("__DEVSY_POSTHOG_API_KEY__", "test-key")
  return import("../analytics.js")
}

describe("analytics opt-out", () => {
  beforeEach(() => {
    capture.mockClear()
    postHogCtor.mockClear()
    for (const name of OPT_OUT_VARS) vi.stubEnv(name, undefined)
  })

  afterEach(() => {
    vi.unstubAllEnvs()
    vi.unstubAllGlobals()
  })

  it("sends events when no opt-out is set", async () => {
    const analytics = await loadAnalytics()
    analytics.initAnalytics()
    analytics.trackEvent("app_started", { source: "test" })
    expect(postHogCtor).toHaveBeenCalledTimes(1)
    expect(capture).toHaveBeenCalledTimes(1)
  })

  it.each([
    ["DO_NOT_TRACK", "1"],
    ["DO_NOT_TRACK", "true"],
    ["DO_NOT_TRACK", "TRUE"],
    ["DO_NOT_TRACK", "True"],
    ["DEVSY_DISABLE_TELEMETRY", "true"],
  ])("creates no client and sends nothing when %s=%s", async (name, value) => {
    vi.stubEnv(name, value)
    const analytics = await loadAnalytics()
    analytics.initAnalytics()
    analytics.trackEvent("app_started")
    expect(postHogCtor).not.toHaveBeenCalled()
    expect(capture).not.toHaveBeenCalled()
  })

  it.each(["", "0", "false", "yes", " 1", "true "])(
    "ignores DO_NOT_TRACK=%j",
    async (value) => {
      vi.stubEnv("DO_NOT_TRACK", value)
      const analytics = await loadAnalytics()
      analytics.initAnalytics()
      expect(postHogCtor).toHaveBeenCalledTimes(1)
    },
  )

  it.each(["", "false", "0", "1", "TRUE"])(
    "ignores DEVSY_DISABLE_TELEMETRY=%j",
    async (value) => {
      vi.stubEnv("DEVSY_DISABLE_TELEMETRY", value)
      const analytics = await loadAnalytics()
      analytics.initAnalytics()
      expect(postHogCtor).toHaveBeenCalledTimes(1)
    },
  )

  it("hands out an identifier only when telemetry is on", async () => {
    const analytics = await loadAnalytics()
    expect(analytics.getAnalyticsDistinctId()).not.toBe("")
    vi.stubEnv("DO_NOT_TRACK", "1")
    expect(analytics.getAnalyticsDistinctId()).toBe("")
  })

  it("hashes a workspace reference only while telemetry is on", async () => {
    const analytics = await loadAnalytics()
    expect(analytics.hashWorkspaceRef("ws")).toBe("")
    analytics.initAnalytics()
    expect(analytics.hashWorkspaceRef("ws")).toMatch(/^[0-9a-f]{16}$/)
    vi.stubEnv("DO_NOT_TRACK", "1")
    expect(analytics.hashWorkspaceRef("ws")).toBe("")
  })

  it("stops sending when the opt-out is set after init", async () => {
    const analytics = await loadAnalytics()
    analytics.initAnalytics()
    vi.stubEnv("DO_NOT_TRACK", "1")
    analytics.trackEvent("app_started")
    expect(capture).not.toHaveBeenCalled()
  })
})
