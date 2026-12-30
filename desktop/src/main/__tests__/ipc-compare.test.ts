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

describe("guarded comparison IPC", () => {
  const tree = "a".repeat(40)
  function handler(channel: string) {
    vi.mocked(ipcMain.handle).mockClear()
    const cli = { runRaw: vi.fn().mockResolvedValue("diff") }
    registerCompareIpc({ cli } as unknown as IpcDependencies)
    const invoke = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([name]) => name === channel)?.[1]
    return { cli, invoke: (args: object) => invoke?.({} as never, args) }
  }

  it("runs the explicit check and validates the returned identity", async () => {
    vi.mocked(ipcMain.handle).mockClear()
    const request = {
      name: "demo",
      candidate: "one",
      tree,
      provider: "remote",
      command: "npm test",
    }
    const result = {
      comparison: "demo",
      candidate: "one",
      tree,
      provider: "remote",
      passed: true,
    }
    const cli = { run: vi.fn().mockResolvedValue(result) }
    registerCompareIpc({ cli } as unknown as IpcDependencies)
    const invoke = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([name]) => name === "compare_check")?.[1]
    expect(await invoke?.({} as never, request)).toEqual(result)
    expect(cli.run).toHaveBeenCalledWith([
      "agent",
      "compare",
      "check",
      "demo",
      "one",
      "--test-cmd=npm test",
      "--provider=remote",
      `--require-tree=${tree}`,
      "--result-format=json",
    ])
    for (const invalid of [
      null,
      {},
      { ...result, tree: "b".repeat(40) },
      { ...result, provider: "docker" },
      { ...result, candidate: "two" },
      { ...result, comparison: "other" },
      { ...result, passed: "true" },
    ]) {
      cli.run.mockResolvedValueOnce(invalid)
      await expect(invoke?.({} as never, request)).rejects.toThrow()
    }
    cli.run.mockRejectedValueOnce(new Error("test failed"))
    await expect(invoke?.({} as never, request)).rejects.toThrow("test failed")
  })

  it("passes the saved tree to diff and keep", async () => {
    const diff = handler("compare_diff")
    await diff.invoke({ name: "demo", candidate: "one", tree })
    expect(diff.cli.runRaw).toHaveBeenCalledWith([
      "agent",
      "compare",
      "diff",
      "demo",
      "one",
      `--require-tree=${tree}`,
    ])
    const keep = handler("compare_keep")
    await keep.invoke({ name: "demo", candidate: "one", tree })
    expect(keep.cli.runRaw).toHaveBeenCalledWith([
      "agent",
      "compare",
      "keep",
      "demo",
      "one",
      `--require-tree=${tree}`,
    ])
  })

  it.each([undefined, "", "--bad", "a".repeat(39)])(
    "rejects missing or invalid keep trees",
    async (tree) => {
      const keep = handler("compare_keep")
      await expect(
        keep.invoke({ name: "demo", candidate: "one", tree }),
      ).rejects.toThrow("Review the saved change")
      expect(keep.cli.runRaw).not.toHaveBeenCalled()
    },
  )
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
