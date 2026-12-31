import { ChildProcess } from "node:child_process"
import { mkdirSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { describe, expect, it, vi } from "vitest"
import type {
  CompareMatrixRequest,
  ComparePlan,
  CompareStartRequest,
} from "../../shared/compare.js"

vi.mock("electron", () => ({
  app: { getPath: () => tmpdir() },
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

describe("compare_matrix", () => {
  const request: CompareMatrixRequest = {
    name: "demo",
    candidate: "one",
    tree: "a".repeat(40),
    context: "work",
    command: "npm test",
    providers: ["incus", "docker", "offline"],
  }
  const report = {
    comparison: request.name,
    candidate: request.candidate,
    tree: request.tree,
    passed: false,
    targets: [
      { provider: "incus", ran: true, passed: true },
      { provider: "docker", ran: true, passed: false },
      { provider: "offline", ran: false, passed: false },
    ],
  }

  function setup(
    stdout = JSON.stringify(report, null, 2),
    code = 1,
    profile = request.context,
  ) {
    vi.mocked(ipcMain.handle).mockClear()
    const state = { currentContext: vi.fn().mockReturnValue(profile) }
    const runStreaming = vi.fn<IpcDependencies["cli"]["runStreaming"]>(
      async (_args, line, exit) => {
        for (const value of stdout.split("\n")) await line(value, "stdout")
        await line("diagnostics are not part of the report", "stderr")
        exit(code)
        return new ChildProcess()
      },
    )
    registerCompareIpc({
      cli: { runStreaming },
      state,
    } as unknown as IpcDependencies)
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([name]) => name === "compare_matrix")?.[1]
    return {
      runStreaming,
      state,
      invoke: (input = request) => handler?.({} as never, input),
    }
  }

  it("preserves the check outcome separately from cleanup and setup failures", async () => {
    const targets = [
      {
        provider: "incus",
        ran: true,
        passed: false,
        phase: "command",
        outcome: "passed",
        cleanup_failed: true,
      },
      {
        provider: "docker",
        ran: true,
        passed: false,
        phase: "command",
        outcome: "failed",
        reason: "timed_out",
        cleanup_failed: false,
      },
      {
        provider: "offline",
        ran: false,
        passed: false,
        phase: "preparation",
        outcome: "not_run",
        reason: "preparation_failed",
        cleanup_failed: false,
      },
    ]
    const detailed = { ...report, targets }
    await expect(setup(JSON.stringify(detailed)).invoke()).resolves.toEqual(
      detailed,
    )
    for (const change of [
      { passed: true },
      { ran: false },
      { outcome: "unknown" },
      { reason: "command_failed" },
    ]) {
      const inconsistent = {
        ...report,
        targets: [{ ...targets[0], ...change }, ...targets.slice(1)],
      }
      await expect(
        setup(JSON.stringify(inconsistent)).invoke(),
      ).rejects.toThrow("No valid recheck report")
    }
  })

  it("returns ordered mixed outcomes from a nonzero exit while guarding the exact tree", async () => {
    const { invoke, runStreaming } = setup()
    await expect(invoke()).resolves.toEqual(report)
    expect(runStreaming.mock.calls[0][0]).toEqual([
      "agent",
      "compare",
      "matrix",
      "demo",
      "one",
      `--require-tree=${request.tree}`,
      "--test-cmd=npm test",
      "--result-format=json",
      "--context",
      "work",
      "--target-provider=incus",
      "--target-provider=docker",
      "--target-provider=offline",
    ])
  })

  it.each([
    ["one", ["docker"]],
    ["sixteen", Array.from({ length: 16 }, (_, index) => `provider-${index}`)],
  ] as const)(
    "accepts an all-passed report for %s selected providers",
    async (_label, providers) => {
      const targets = providers.map((provider) => ({
        provider,
        ran: true,
        passed: true,
      }))
      const result = { ...report, passed: true, targets }
      const { invoke } = setup(JSON.stringify(result), 0)
      await expect(
        invoke({ ...request, providers: [...providers] }),
      ).resolves.toEqual(result)
    },
  )

  it.each([
    { providers: [] },
    {
      providers: Array.from({ length: 17 }, (_, index) => `provider-${index}`),
    },
    { providers: ["docker", "docker"] },
    { providers: ["--other=target"] },
    { command: " " },
    { tree: "wrong" },
    { context: "other" },
  ])("rejects invalid requests before running: %j", async (change) => {
    const { invoke, runStreaming } = setup()
    await expect(invoke({ ...request, ...change })).rejects.toThrow()
    expect(runStreaming).not.toHaveBeenCalled()
  })

  it.each([
    ["missing JSON", "", 1],
    ["broken JSON", "{", 1],
    ["wrong comparison", { ...report, comparison: "other" }, 1],
    ["wrong candidate", { ...report, candidate: "two" }, 1],
    ["wrong tree", { ...report, tree: "b".repeat(40) }, 1],
    ["missing target", { ...report, targets: report.targets.slice(0, 2) }, 1],
    ["wrong order", { ...report, targets: [...report.targets].reverse() }, 1],
    [
      "wrong type",
      {
        ...report,
        targets: [
          { ...report.targets[0], ran: "true" },
          ...report.targets.slice(1),
        ],
      },
      1,
    ],
    [
      "not run but passed",
      {
        ...report,
        targets: [
          { ...report.targets[0], ran: false },
          ...report.targets.slice(1),
        ],
      },
      1,
    ],
    ["success with failed targets", { ...report, passed: true }, 0],
    ["failure with zero exit", report, 0],
    [
      "success with nonzero exit",
      {
        ...report,
        passed: true,
        targets: report.targets.map((target) => ({
          ...target,
          ran: true,
          passed: true,
        })),
      },
      1,
    ],
    ["interrupted process", report, -1],
  ] as const)(
    "rejects %s without showing verdicts",
    async (_label, value, code) => {
      const { invoke } = setup(
        typeof value === "string" ? value : JSON.stringify(value),
        code,
      )
      await expect(invoke()).rejects.toThrow("No valid recheck report")
    },
  )

  it("rejects a report after the profile switches during the run", async () => {
    const { invoke, state } = setup()
    state.currentContext
      .mockReturnValueOnce(request.context)
      .mockReturnValue("other")
    await expect(invoke()).rejects.toThrow("active profile changed")
  })
})

describe("compare_plan", () => {
  const request: CompareStartRequest = {
    context: "work",
    name: "demo",
    source: join(tmpdir(), "repo", "src"),
    task: "update the docs",
    agents: ["mine=run --task"],
    tries: 2,
    provider: "docker",
    candidateProviders: { "mine-2": "remote" },
    testCommand: "npm test",
    includeUncommitted: true,
  }
  const plan: ComparePlan = {
    name: "demo",
    source: join(tmpdir(), "repo"),
    tries: 2,
    hasTests: true,
    parallel: 3,
    candidates: [
      {
        id: "mine-1",
        agent: "mine",
        try: 1,
        workspace: "cmp-demo-mine-1",
        provider: "docker",
      },
      {
        id: "mine-2",
        agent: "mine",
        try: 2,
        workspace: "cmp-demo-mine-2",
        provider: "remote",
      },
    ],
  }

  function setup(output: unknown = plan) {
    vi.mocked(ipcMain.handle).mockClear()
    const cli = {
      run: vi.fn().mockResolvedValue(output),
      startDetached: vi.fn().mockResolvedValue(1),
    }
    const state = { currentContext: vi.fn().mockReturnValue("work") }
    registerCompareIpc({ cli, state } as unknown as IpcDependencies)
    const invoke = (channel: string, input = request) => {
      const handler = vi
        .mocked(ipcMain.handle)
        .mock.calls.find(([name]) => name === channel)?.[1]
      return handler?.({} as never, input)
    }
    return { cli, state, invoke }
  }

  it("shares launch arguments and profile but adds only the plan flags and never detaches", async () => {
    const { cli, invoke } = setup()
    await expect(invoke("compare_plan")).resolves.toEqual(plan)
    expect(cli.startDetached).not.toHaveBeenCalled()
    expect(cli.run).toHaveBeenCalledTimes(1)
    const [args] = cli.run.mock.calls[0]
    expect(args).toEqual([
      "agent",
      "compare",
      "run",
      "--dry-run",
      "--result-format=json",
      "demo",
      "--source",
      request.source,
      "--task",
      request.task,
      "--tries",
      "2",
      "--context",
      "work",
      "--provider",
      "docker",
      "--agent",
      "mine=run --task",
      "--candidate-provider",
      "mine-2=remote",
      "--test-cmd",
      "npm test",
      "--include-uncommitted",
    ])
    cli.run.mockRejectedValueOnce(new Error("not found")).mockResolvedValue({})
    await expect(invoke("compare_start")).resolves.toBeUndefined()
    expect(cli.startDetached).toHaveBeenCalledWith(
      args.filter(
        (arg: string) => !["--dry-run", "--result-format=json"].includes(arg),
      ),
      expect.any(String),
    )
    expect(cli.run).toHaveBeenLastCalledWith([
      "agent",
      "compare",
      "status",
      "demo",
      "--context",
      "work",
    ])
  })

  it.each([
    ["missing data", null],
    ["wrong name", { ...plan, name: "other" }],
    ["invalid concurrency", { ...plan, parallel: 0 }],
    ["wrong test setting", { ...plan, hasTests: false }],
    ["missing candidate", { ...plan, candidates: plan.candidates.slice(0, 1) }],
    [
      "wrong try order",
      { ...plan, candidates: [...plan.candidates].reverse() },
    ],
    [
      "wrong provider",
      {
        ...plan,
        candidates: [
          plan.candidates[0],
          { ...plan.candidates[1], provider: "docker" },
        ],
      },
    ],
    [
      "duplicate workspace",
      {
        ...plan,
        candidates: [
          plan.candidates[0],
          { ...plan.candidates[1], workspace: plan.candidates[0].workspace },
        ],
      },
    ],
  ])("rejects %s without launching", async (_label, output) => {
    const { cli, invoke } = setup(output)
    await expect(invoke("compare_plan")).rejects.toThrow("does not match")
    expect(cli.startDetached).not.toHaveBeenCalled()
  })

  it("rejects a mismatched profile before invoking the CLI and after it returns", async () => {
    const { cli, state, invoke } = setup()
    await expect(
      invoke("compare_plan", { ...request, context: "other" }),
    ).rejects.toThrow("profile changed")
    expect(cli.run).not.toHaveBeenCalled()
    state.currentContext.mockReturnValueOnce("work").mockReturnValue("other")
    await expect(invoke("compare_plan")).rejects.toThrow("profile changed")
  })

  it("surfaces a CLI error without trying a launch as a fallback", async () => {
    const { cli, invoke } = setup()
    cli.run.mockRejectedValue(new Error("unknown flag: --dry-run"))
    await expect(invoke("compare_plan")).rejects.toThrow("unknown flag")
    expect(cli.run).toHaveBeenCalledTimes(1)
    expect(cli.startDetached).not.toHaveBeenCalled()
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
        mkdirSync(join(tmpdir(), "comparisons"), { recursive: true })
        writeFileSync(
          join(tmpdir(), "comparisons", `${request.name}.log`),
          "no such agent\n",
        )
        return 2 ** 30
      },
    )
    try {
      await expect(start()).rejects.toThrow("no such agent")
    } finally {
      rmSync(join(tmpdir(), "comparisons", `${request.name}.log`), {
        force: true,
      })
    }
  })
})
