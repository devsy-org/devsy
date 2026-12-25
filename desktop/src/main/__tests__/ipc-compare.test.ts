import { describe, expect, it, vi } from "vitest"

vi.mock("electron", () => ({
  app: { getPath: () => "/tmp" },
  dialog: {},
  ipcMain: { handle: vi.fn() },
}))
vi.mock("../analytics.js", () => ({ trackEvent: vi.fn() }))

import { compareRunArgs } from "../ipc/compare.js"

describe("compareRunArgs", () => {
  it("builds the run command from the form", () => {
    expect(
      compareRunArgs({
        name: "demo",
        source: "/repo",
        task: "do it",
        agents: ["claude", "mine=run"],
        tries: 2,
        testCommand: "npm test",
        includeUncommitted: true,
      }),
    ).toEqual([
      "compare",
      "run",
      "demo",
      "--source",
      "/repo",
      "--task",
      "do it",
      "--tries",
      "2",
      "--agent",
      "claude",
      "--agent",
      "mine=run",
      "--test-cmd",
      "npm test",
      "--include-uncommitted",
    ])
  })

  it("leaves optional flags out", () => {
    const args = compareRunArgs({
      name: "demo",
      source: "/repo",
      task: "do it",
      agents: ["claude"],
      tries: 1,
    })
    expect(args).not.toContain("--test-cmd")
    expect(args).not.toContain("--include-uncommitted")
  })
})
