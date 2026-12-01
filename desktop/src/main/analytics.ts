import { createHmac } from "node:crypto"
import { arch, homedir, platform } from "node:os"
import { app } from "electron"
import { PostHog } from "posthog-node"
import { mainLog } from "./logging.js"
import { machineIdSync } from "./machine-id.js"

declare const __DEVSY_POSTHOG_API_KEY__: string | undefined
// `typeof` guard keeps the module loadable under vitest, which doesn't
// apply Vite's `define` replacement at test time.
const DEVSY_POSTHOG_API_KEY =
  typeof __DEVSY_POSTHOG_API_KEY__ === "string" ? __DEVSY_POSTHOG_API_KEY__ : ""
const POSTHOG_HOST = "https://us.i.posthog.com"

let client: PostHog | null = null
let distinctId = ""

// Empty when opted out, so the machine id is never read and the CLI is not
// handed an identifier.
export function getAnalyticsDistinctId(): string {
  if (isTelemetryDisabled()) return ""
  return distinctId || getDistinctId()
}

export function hashWorkspaceRef(workspaceId: string): string {
  if (!client || isTelemetryDisabled()) return ""
  return createHmac("sha256", getAnalyticsDistinctId())
    .update(workspaceId)
    .digest("hex")
    .slice(0, 16)
}

// machineIdSync spawns a subprocess; cache so it runs at most once per process.
let cachedDistinctId = ""

function getDistinctId(): string {
  if (cachedDistinctId) return cachedDistinctId
  const id = machineIdSync()
  const home = homedir()
  const mac = createHmac("sha256", id)
  mac.update(home)
  cachedDistinctId = mac.digest("hex")
  return cachedDistinctId
}

// DO_NOT_TRACK is the community opt-out signal (consoledonottrack.com). The
// CLI reads it the same way: only "1" and "true" (any letter case) opt out.
function isTelemetryDisabled(): boolean {
  const doNotTrack = process.env.DO_NOT_TRACK ?? ""
  return (
    process.env.DEVSY_DISABLE_TELEMETRY === "true" ||
    doNotTrack === "1" ||
    doNotTrack.toLowerCase() === "true"
  )
}

export function initAnalytics(): void {
  if (isTelemetryDisabled()) return
  if (!DEVSY_POSTHOG_API_KEY) {
    mainLog.warn("[telemetry] analytics disabled: API key not configured")
    return
  }

  distinctId = getDistinctId()
  client = new PostHog(DEVSY_POSTHOG_API_KEY, {
    host: POSTHOG_HOST,
    flushAt: 20,
    flushInterval: 30_000,
    disableGeoip: false,
    isServer: false,
  })
}

export function trackEvent(
  name: string,
  properties?: Record<string, unknown>,
): void {
  if (!client || isTelemetryDisabled()) return

  client.capture({
    distinctId,
    event: name,
    properties: {
      app_version: app.getVersion(),
      os_name: platform(),
      os_arch: arch(),
      ...properties,
    },
  })
}

export async function shutdownAnalytics(): Promise<void> {
  if (!client) return
  await client.shutdown()
  client = null
}
