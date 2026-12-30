import { createHmac } from "node:crypto"
import { arch, homedir, platform } from "node:os"
import { app } from "electron"
import {
  type AnalyticsBackend,
  createAnalyticsBackend,
} from "./analytics-backend.js"
import { mainLog } from "./logging.js"
import { machineIdSync } from "./machine-id.js"
import { isTelemetryDisabled } from "./telemetry-env.js"

declare const __DEVSY_ANALYTICS_KEY__: string | undefined
// `typeof` guard keeps the module loadable under vitest, which doesn't
// apply Vite's `define` replacement at test time.
const DEVSY_ANALYTICS_KEY =
  typeof __DEVSY_ANALYTICS_KEY__ === "string" ? __DEVSY_ANALYTICS_KEY__ : ""

let backend: AnalyticsBackend | null = null
let distinctId = ""

export const PUBLIC_PROVIDER_NAMES: readonly string[] = [
  "apple",
  "aws",
  "azure",
  "civo",
  "digitalocean",
  "docker",
  "docker-sandbox",
  "dockerless",
  "ecs",
  "gcloud",
  "harvester",
  "hetzner",
  "incus",
  "kubernetes",
  "lima",
  "microsandbox",
  "orbstack",
  "podman",
  "ssh",
  "terraform",
]

export function publicProviderName(name?: string): string | undefined {
  if (!name) return undefined
  return PUBLIC_PROVIDER_NAMES.includes(name) ? name : "custom"
}

const RENDERER_EVENTS = [
  "session_start",
  "session_end",
  "page_view",
  "engagement",
]

const RENDERER_PROPERTIES = [
  "path",
  "screen",
  "feature",
  "type",
  "ide",
  "setting",
  "duration_ms",
]

const SAFE_VALUE = /^[A-Za-z0-9_-]{1,64}$/
const SAFE_ROUTE = /^\/(?:[a-z-]+(?:\/(?:new|add|:id))?)?$/

export function rendererEvent(
  name: unknown,
  input?: Record<string, unknown>,
): { name: string; properties: Record<string, unknown> } | null {
  if (typeof name !== "string" || !RENDERER_EVENTS.includes(name)) return null
  const properties: Record<string, unknown> = {}
  for (const key of RENDERER_PROPERTIES) {
    const value = input?.[key]
    if (typeof value === "number") properties[key] = value
    if (typeof value !== "string") continue
    const routeKey = key === "path" || key === "screen"
    if (SAFE_VALUE.test(value) || (routeKey && SAFE_ROUTE.test(value)))
      properties[key] = value
  }
  return { name, properties }
}

// Empty when opted out, so the machine id is never read and the CLI is not
// handed an identifier.
export function getAnalyticsDistinctId(): string {
  if (isTelemetryDisabled()) return ""
  return distinctId || getDistinctId()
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

function activeBackend(): AnalyticsBackend | null {
  if (isTelemetryDisabled() || !DEVSY_ANALYTICS_KEY) return null
  if (backend) return backend

  distinctId = getDistinctId()
  backend = createAnalyticsBackend(DEVSY_ANALYTICS_KEY)
  return backend
}

export function initAnalytics(): void {
  if (!DEVSY_ANALYTICS_KEY && !isTelemetryDisabled()) {
    mainLog.warn("Devsy analytics disabled: not configured in this build")
    return
  }
  activeBackend()
}

export function trackEvent(
  name: string,
  properties?: Record<string, unknown>,
): void {
  activeBackend()?.send({
    distinctId,
    name,
    properties: {
      app_version: app.getVersion(),
      os_name: platform(),
      os_arch: arch(),
      ...properties,
    },
  })
}

export async function shutdownAnalytics(): Promise<void> {
  if (!backend) return
  await backend.shutdown()
  backend = null
}
