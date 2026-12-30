import { mkdirSync, rmSync, writeFileSync } from "node:fs"
import { describe, expect, it, vi } from "vitest"

vi.mock("electron", () => ({
  app: { getPath: () => "/tmp" },
  dialog: {},
  ipcMain: { handle: vi.fn() },
}))
vi.mock("../analytics.js", () => ({ trackEvent: vi.fn() }))

import { ipcMain } from "electron"
import { compareRunArgs, registerCompareIpc } from "../ipc/compare.js"
import type { IpcDependencies } from "../ipc/dependencies.js"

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
      "agent",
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

  it("names the chosen provider", () => {
    const args = compareRunArgs({
      name: "demo",
      source: "/repo",
      task: "do it",
      agents: ["claude"],
      tries: 1,
      provider: "docker",
    })
    expect(args.join(" ")).toContain("--provider docker")
  })

  it("passes each candidate provider without overriding the default", () => {
    const args = compareRunArgs({
      name: "demo",
      source: "/repo",
      task: "do it",
      agents: ["claude", "mine=run"],
      tries: 2,
      candidateProviders: { "claude-1": "docker", "mine-2": "remote" },
    })
    expect(args).toContainEqual("--candidate-provider")
    expect(
      args.slice(
        args.indexOf("--candidate-provider"),
        args.indexOf("--candidate-provider") + 4,
      ),
    ).toEqual([
      "--candidate-provider",
      "claude-1=docker",
      "--candidate-provider",
      "mine-2=remote",
    ])
    expect(args).not.toContain("--provider")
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

describe("compare_start", () => {
  const request = {
    name: "demo",
    source: "/repo",
    task: "do it",
    agents: ["claude"],
    tries: 1,
  }

  function register(
    run: () => Promise<unknown>,
    start: () => Promise<number>,
    input = request,
  ) {
    vi.mocked(ipcMain.handle).mockClear()
    const cli = { run: vi.fn(run), startDetached: vi.fn(start) }
    registerCompareIpc({ cli } as unknown as IpcDependencies)
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([channel]) => channel === "compare_start")?.[1]
    return { cli, start: () => handler?.({} as never, input) }
  }

  it("rejects a provider for a missing candidate before launching", async () => {
    const { cli, start } = register(
      async () => {
        throw new Error("not found")
      },
      async () => 1,
      {
        ...request,
        candidateProviders: { "claude-1": "docker" },
      } as typeof request,
    )
    await expect(start()).rejects.toThrow("valid provider")
    expect(cli.startDetached).not.toHaveBeenCalled()
  })

  it("refuses a name that is already taken", async () => {
    const { cli, start } = register(
      async () => ({}),
      async () => 1,
    )
    await expect(start()).rejects.toThrow("already exists")
    expect(cli.startDetached).not.toHaveBeenCalled()
  })

  it("opens a saved comparison even if every candidate failed at once", async () => {
    let saved = false
    const { start } = register(
      async () => {
        if (!saved) throw new Error("not found")
        return {}
      },
      async () => {
        saved = true
        throw new Error("1 of 1 candidates did not finish")
      },
    )
    await expect(start()).resolves.toBeUndefined()
  })

  it("reports a run that never saved anything", async () => {
    const { start } = register(
      async () => {
        throw new Error("not found")
      },
      async () => {
        throw new Error("not a git repository")
      },
    )
    await expect(start()).rejects.toThrow("not a git repository")
  })

  it("reports a run that died before saving anything", async () => {
    const { start } = register(
      async () => {
        throw new Error("not found")
      },
      async () => 2 ** 30,
    )
    await expect(start()).rejects.toThrow("did not start")
  })

  it("shows the last thing a dead run logged", async () => {
    const { start } = register(
      async () => {
        throw new Error("not found")
      },
      async () => {
        mkdirSync("/tmp/comparisons", { recursive: true })
        writeFileSync(`/tmp/comparisons/${request.name}.log`, "no such agent\n")
        return 2 ** 30
      },
    )
    try {
      await expect(start()).rejects.toThrow("no such agent")
    } finally {
      rmSync(`/tmp/comparisons/${request.name}.log`, { force: true })
    }
  })
})
