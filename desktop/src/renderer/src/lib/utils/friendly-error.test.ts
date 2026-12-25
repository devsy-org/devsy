import { describe, expect, it } from "vitest"
import { friendlyError } from "$shared/friendly-error.js"

describe("friendlyError", () => {
  it("says what happened and keeps the CLI's next step and text", () => {
    expect(
      friendlyError({
        code: "disk_full",
        message: "write /x: no space left on device",
        hint: "Free some disk space.",
      }),
    ).toEqual({
      summary: "The disk is full.",
      next: "Free some disk space.",
      details: "write /x: no space left on device",
    })
  })

  it("names the cause of a failed build when the CLI knows it", () => {
    const failure = { code: "BUILD_FAILED_RECOVERABLE", message: "boom" }
    expect(friendlyError(failure)?.summary).toBe(
      "The dev container could not be built.",
    )
    expect(
      friendlyError({ ...failure, context: { cause: "image_not_found" } })
        ?.summary,
    ).toBe("The container image doesn't exist.")
  })

  it("leaves unknown errors as they are", () => {
    expect(friendlyError({ code: "UNKNOWN", message: "x" })).toBeUndefined()
    expect(friendlyError({ code: "toString", message: "x" })).toBeUndefined()
    expect(friendlyError(undefined)).toBeUndefined()
  })
})
