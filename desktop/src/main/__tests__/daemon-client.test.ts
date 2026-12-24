import { homedir } from "node:os"
import { join } from "node:path"
import { describe, expect, it } from "vitest"
import { getDefaultSocketPath } from "../daemon-client.js"

describe("getDefaultSocketPath", () => {
  it.skipIf(process.platform === "win32")(
    "keeps the daemon socket inside the user's home",
    () => {
      expect(getDefaultSocketPath()).toBe(
        join(homedir(), ".devsy", "devsy-local.sock"),
      )
    },
  )
})
