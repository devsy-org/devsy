import { readFileSync } from "node:fs"
import { join } from "node:path"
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
  vi.stubGlobal("__DEVSY_ANALYTICS_KEY__", "test-key")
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

  it("follows the app switch in both directions", async () => {
    const analytics = await loadAnalytics()
    const env = await import("../telemetry-env.js")
    env.setSettingOptOut(true)
    analytics.initAnalytics()
    analytics.trackEvent("app_open")
    expect(postHogCtor).not.toHaveBeenCalled()

    env.setSettingOptOut(false)
    analytics.trackEvent("app_open")
    expect(capture).toHaveBeenCalledTimes(1)
  })

  it("sends nothing when the current context opts out", async () => {
    const analytics = await loadAnalytics()
    const env = await import("../telemetry-env.js")
    await env.refreshContextOptOut(async () => ({
      TELEMETRY: { value: "false" },
    }))
    analytics.trackEvent("app_open")
    expect(capture).not.toHaveBeenCalled()
    expect(env.telemetryBlockedBy()).toBe("context")

    await env.refreshContextOptOut(async () => ({
      TELEMETRY: { value: "true" },
    }))
    analytics.trackEvent("app_open")
    expect(capture).toHaveBeenCalledTimes(1)
  })

  it("sends nothing when the context cannot be read", async () => {
    const analytics = await loadAnalytics()
    const env = await import("../telemetry-env.js")
    await env.refreshContextOptOut(async () => {
      throw new Error("no CLI")
    })
    analytics.trackEvent("app_open")
    expect(capture).not.toHaveBeenCalled()
  })

  it("reports a provider the user named as custom", async () => {
    const analytics = await loadAnalytics()
    expect(analytics.publicProviderName("docker")).toBe("docker")
    expect(analytics.publicProviderName("acme-prod-host")).toBe("custom")
    expect(analytics.publicProviderName(undefined)).toBeUndefined()
  })

  it("lists every provider in the catalog as public", async () => {
    const analytics = await loadAnalytics()
    const catalog = JSON.parse(
      readFileSync(
        join(__dirname, "../../../../internal/providercatalog/providers.json"),
        "utf-8",
      ),
    ) as { providers: { name: string }[] }
    expect(analytics.PUBLIC_PROVIDER_NAMES).toEqual(
      expect.arrayContaining(catalog.providers.map((entry) => entry.name)),
    )
  })

  it("keeps names and paths out of renderer events", async () => {
    const analytics = await loadAnalytics()
    expect(
      analytics.rendererEvent("page_view", {
        path: "/workspaces/:id",
        screen: "workspace_detail",
        source: "github.com/acme/app",
        ide: "/home/me/editor",
      }),
    ).toEqual({
      name: "page_view",
      properties: { path: "/workspaces/:id", screen: "workspace_detail" },
    })
    expect(
      analytics.rendererEvent("page_view", { path: "/workspaces/my app" }),
    ).toEqual({ name: "page_view", properties: {} })
    expect(analytics.rendererEvent("acme_project", {})).toBeNull()
  })

  it("stops sending when the opt-out is set after init", async () => {
    const analytics = await loadAnalytics()
    analytics.initAnalytics()
    vi.stubEnv("DO_NOT_TRACK", "1")
    analytics.trackEvent("app_started")
    expect(capture).not.toHaveBeenCalled()
  })
})
