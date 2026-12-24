const OPT_OUT_VARS = ["DEVSY_DISABLE_TELEMETRY", "DO_NOT_TRACK"] as const
const DISTINCT_ID_VAR = "DEVSY_TELEMETRY_DISTINCT_ID"

export type TelemetryBlock = "environment" | "context"

let settingOptOut = false
let contextOptOut = false

export function setSettingOptOut(optOut: boolean): void {
  settingOptOut = optOut
}

export function setContextOptOut(optOut: boolean): void {
  contextOptOut = optOut
}

function isDisabledByEnv(): boolean {
  const doNotTrack = process.env.DO_NOT_TRACK ?? ""
  return (
    process.env.DEVSY_DISABLE_TELEMETRY === "true" ||
    doNotTrack === "1" ||
    doNotTrack.toLowerCase() === "true"
  )
}

export function telemetryBlockedBy(): TelemetryBlock | null {
  if (isDisabledByEnv()) return "environment"
  if (contextOptOut) return "context"
  return null
}

export function isTelemetryDisabled(): boolean {
  return settingOptOut || telemetryBlockedBy() !== null
}

export async function refreshContextOptOut(
  readOptions: () => Promise<unknown>,
): Promise<void> {
  try {
    const options = (await readOptions()) as
      | Record<string, { value?: string } | undefined>
      | undefined
    setContextOptOut(options?.TELEMETRY?.value === "false")
  } catch {
    setContextOptOut(true)
  }
}

// Applied when a child starts, not when its environment is built, so an
// opt-out set later still reaches it. Opted out, the child gets no telemetry
// identifier, from any source, and sees the same opt-out the app saw.
export function withTelemetryOptOut<
  T extends Record<string, string | undefined>,
>(env: T): T {
  const byEnv = isDisabledByEnv()
  if (!byEnv && !isTelemetryDisabled()) return env
  const out: Record<string, string | undefined> = { ...env }
  // Windows reads variable names without regard to case, so every spelling goes.
  const owned = new Set<string>([DISTINCT_ID_VAR, ...OPT_OUT_VARS])
  for (const key of Object.keys(out)) {
    if (owned.has(key.toUpperCase())) delete out[key]
  }
  for (const name of OPT_OUT_VARS) {
    const value = process.env[name]
    if (value !== undefined) out[name] = value
  }
  if (!byEnv && settingOptOut) out.DEVSY_DISABLE_TELEMETRY = "true"
  return out as T
}
