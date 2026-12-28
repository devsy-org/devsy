// @vitest-environment node
import { describe, expect, it } from "vitest"
import { normalizeAppSettings, sanitizeAppSettingsPatch } from "../app-settings"
import { parseWslList, wslArgs, wslEnv, wslErrorMessage } from "../wsl"

describe("WSL invocation", () => {
  it("passes workspace arguments as positional parameters", () => {
    expect(
      wslArgs({ distribution: "Ubuntu", devsyPath: "" }, ["status", "a b;c"]),
    ).toEqual([
      "--distribution",
      "Ubuntu",
      "--exec",
      "sh",
      "-lc",
      'exec "$0" "$@"',
      "devsy",
      "status",
      "a b;c",
    ])
  })

  it("forwards the telemetry opt-out into WSL", () => {
    const env = wslEnv({
      DEVSY_DISABLE_TELEMETRY: "true",
      WSLENV: "FOO/p:DEVSY_UI/w",
    })
    expect(env.WSLENV).toBe("FOO/p:DEVSY_UI/u:DEVSY_DISABLE_TELEMETRY/u")
    expect(env.WSL_UTF8).toBe("1")
  })
})

describe("WSL output", () => {
  it("reads a list that follows login shell output", () => {
    const stdout = `welcome\n[{"id":"demo","provider":{"name":"docker"},"source":{"gitRepository":"repo"}}]\n`
    expect(parseWslList(stdout)).toEqual([
      { id: "demo", label: "demo", source: "repo", provider: "docker" },
    ])
  })

  it("treats null as an empty list", () => {
    expect(parseWslList("null\n")).toEqual([])
  })

  it("explains a missing CLI and a missing WSL", () => {
    expect(wslErrorMessage({ code: 127 })).toContain("not found in WSL")
    expect(wslErrorMessage({ code: "ENOENT" })).toContain("not installed")
    expect(
      wslErrorMessage({ code: 1, stdout: "There is no distribution\r\n" }),
    ).toBe("There is no distribution")
  })
})

describe("WSL settings", () => {
  it("is off by default and drops option-like values", () => {
    const settings = normalizeAppSettings({ wslDistribution: "--shutdown" })
    expect(settings.showWslWorkspaces).toBe(false)
    expect(settings.wslDistribution).toBe("")
    expect(() => sanitizeAppSettingsPatch({ wslDevsyPath: "-x" })).toThrow()
  })
})
