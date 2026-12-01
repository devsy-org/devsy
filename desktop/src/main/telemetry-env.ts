const OPT_OUT_VARS = ["DEVSY_DISABLE_TELEMETRY", "DO_NOT_TRACK"] as const
const DISTINCT_ID_VAR = "DEVSY_TELEMETRY_DISTINCT_ID"

// DO_NOT_TRACK is the community opt-out signal (consoledonottrack.com). The
// CLI reads it the same way: only "1" and "true" (any letter case) opt out.
export function isTelemetryDisabled(): boolean {
  const doNotTrack = process.env.DO_NOT_TRACK ?? ""
  return (
    process.env.DEVSY_DISABLE_TELEMETRY === "true" ||
    doNotTrack === "1" ||
    doNotTrack.toLowerCase() === "true"
  )
}

// Applied when a child starts, not when its environment is built, so an
// opt-out set later still reaches it. Opted out, the child gets no telemetry
// identifier, from any source, and sees the same opt-out the app saw.
export function withTelemetryOptOut<
  T extends Record<string, string | undefined>,
>(env: T): T {
  if (!isTelemetryDisabled()) return env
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
  return out as T
}
