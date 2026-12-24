import { describe, expect, it, vi } from "vitest"

vi.mock("electron", () => ({ dialog: {} }))

import { trustPrompt } from "../workspace-trust.js"

const error = (context?: Record<string, string>) => ({
  code: "workspace_untrusted",
  message: "untrusted",
  context,
})

describe("trustPrompt", () => {
  it("lists what the source asks for and defaults to Cancel", () => {
    const prompt = trustPrompt(
      error({
        source: "github.com/acme/api",
        settings: "run commands on this computer\nuse your files",
      }),
    )

    expect(prompt?.message).toBe("Do you trust github.com/acme/api?")
    expect(prompt?.detail).toContain("• run commands on this computer")
    expect(prompt?.detail).toContain("• use your files")
    expect(prompt?.buttons).toEqual(["Cancel", "Trust and remember"])
    expect(prompt?.defaultId).toBe(0)
    expect(prompt?.cancelId).toBe(0)
  })

  it("removes control and direction characters from repository text", () => {
    const prompt = trustPrompt(
      error({ source: "a\u202Eb", settings: "run\u001b[2J this" }),
    )

    expect(prompt?.message).toBe("Do you trust a b?")
    expect(prompt?.detail).toContain("• run [2J this")
  })

  it("says how many settings are not shown", () => {
    const settings = Array.from({ length: 23 }, (_, i) => `mount ${i}`)
    const prompt = trustPrompt(
      error({ source: "s", settings: settings.join("\n") }),
    )

    expect(prompt?.detail).toContain("…and 3 more")
  })

  it("offers no trust without a source and settings", () => {
    expect(trustPrompt(error())).toBeNull()
    expect(trustPrompt(error({ source: "s", settings: "" }))).toBeNull()
    expect(
      trustPrompt({ ...error({ source: "s", settings: "x" }), code: "other" }),
    ).toBeNull()
  })
})
