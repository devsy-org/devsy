import { afterEach, describe, expect, it, vi } from "vitest"
import { redactSensitiveText } from "../ipc/progress.js"

vi.mock("../logging.js", () => ({ mainLog: { warn: vi.fn() } }))
vi.mock("../renderer-events.js", () => ({ sendRendererEvent: vi.fn() }))

describe("redactSensitiveText", () => {
  afterEach(() => vi.unstubAllEnvs())

  it.each(["1", "no", "yes", "true", "FALSE", "null"])(
    "leaves the text alone for the switch value %s",
    (value) => {
      vi.stubEnv("DEVSY_TEST_AUTH", value)
      const text = `step 1: ${value}`
      expect(redactSensitiveText(text)).toBe(text)
    },
  )

  it("masks a secret of four or more characters", () => {
    vi.stubEnv("DEVSY_TEST_TOKEN", "s3cr")
    expect(redactSensitiveText("token s3cr sent")).toBe("token *** sent")
  })
})
