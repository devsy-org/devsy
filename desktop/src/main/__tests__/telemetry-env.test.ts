// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest"
import { isTelemetryDisabled, withTelemetryOptOut } from "../telemetry-env.js"

const ENV: Record<string, string> = {
  DEVSY_TELEMETRY_DISTINCT_ID: "id",
  KEEP: "1",
}

describe("withTelemetryOptOut", () => {
  afterEach(() => vi.unstubAllEnvs())

  it("returns the environment unchanged when telemetry is on", () => {
    vi.stubEnv("DO_NOT_TRACK", undefined)
    vi.stubEnv("DEVSY_DISABLE_TELEMETRY", undefined)
    expect(withTelemetryOptOut(ENV)).toBe(ENV)
  })

  it.each([
    ["DO_NOT_TRACK", "1"],
    ["DO_NOT_TRACK", "True"],
    ["DEVSY_DISABLE_TELEMETRY", "true"],
  ])("drops the identifier and carries %s=%s", (name, value) => {
    vi.stubEnv(name, value)
    const out = withTelemetryOptOut({ ...ENV })
    expect("DEVSY_TELEMETRY_DISTINCT_ID" in out).toBe(false)
    expect(out[name]).toBe(value)
    expect(out.KEEP).toBe("1")
  })

  it("drops every spelling of the identifier and of a stale opt-out", () => {
    vi.stubEnv("DO_NOT_TRACK", "1")
    vi.stubEnv("DEVSY_DISABLE_TELEMETRY", undefined)
    const input: Record<string, string> = {
      ...ENV,
      devsy_telemetry_distinct_id: "lower",
      Devsy_Telemetry_Distinct_Id: "mixed",
      do_not_track: "0",
    }
    const out = withTelemetryOptOut(input)
    expect(Object.keys(out).sort()).toEqual(["DO_NOT_TRACK", "KEEP"])
    expect(out.DO_NOT_TRACK).toBe("1")
  })

  it("does not change the environment it is given", () => {
    vi.stubEnv("DO_NOT_TRACK", "1")
    const input = { ...ENV }
    withTelemetryOptOut(input)
    expect(input.DEVSY_TELEMETRY_DISTINCT_ID).toBe("id")
  })

  it.each(["", "0", "false", " 1"])("ignores DO_NOT_TRACK=%j", (value) => {
    vi.stubEnv("DO_NOT_TRACK", value)
    vi.stubEnv("DEVSY_DISABLE_TELEMETRY", undefined)
    expect(isTelemetryDisabled()).toBe(false)
  })
})
