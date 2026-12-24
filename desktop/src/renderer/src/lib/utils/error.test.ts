import { describe, expect, it } from "vitest"
import { extractErrorMessage } from "./error.js"

describe("extractErrorMessage", () => {
  it("drops the Electron IPC wrapper from a rejected call", () => {
    const err = new Error(
      "Error invoking remote method 'provider_add': Error: download failed",
    )

    expect(extractErrorMessage(err)).toBe("download failed")
  })

  it("prefers the structured CLI message", () => {
    const err = Object.assign(new Error("raw"), {
      cliError: { code: "unknown", message: "Docker is not running" },
    })

    expect(extractErrorMessage(err)).toBe("Docker is not running")
  })

  it("keeps other messages unchanged", () => {
    expect(extractErrorMessage(new Error("no such host"))).toBe("no such host")
    expect(extractErrorMessage("plain")).toBe("plain")
  })
})
