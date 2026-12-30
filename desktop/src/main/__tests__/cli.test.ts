// @vitest-environment node
import { execFile, spawn } from "node:child_process"
import { EventEmitter } from "node:events"
import { homedir } from "node:os"
import { join } from "node:path"
import { Readable } from "node:stream"
import { ipcMain } from "electron"
import { beforeEach, describe, expect, it, vi } from "vitest"
import type { AgentTaskMonitor } from "../agent-tasks.js"
import { CliRunner } from "../cli.js"
import { registerAgentTaskIpc } from "../ipc/agents.js"
import { DaemonState } from "../state.js"
import { WorkspaceJobs } from "../workspace-jobs.js"

vi.mock("electron", () => ({ ipcMain: { handle: vi.fn() } }))

const analyticsId = vi.hoisted(() => ({ value: "test-id" }))
vi.mock("../analytics.js", () => ({
  getAnalyticsDistinctId: () => analyticsId.value,
  trackEvent: vi.fn(),
}))

type ExecCb = (
  error: Error | null,
  result: { stdout: string; stderr: string },
) => void

function fakeChild() {
  const child = new EventEmitter() as EventEmitter & {
    stdout: EventEmitter
    stderr: EventEmitter
    stdin: EventEmitter & { end: (input: string) => void; written: string }
  }
  child.stdout = new EventEmitter()
  child.stderr = new EventEmitter()
  const stdin = new EventEmitter() as EventEmitter & {
    end: (input: string) => void
    written: string
  }
  stdin.written = ""
  stdin.end = (input: string) => {
    stdin.written = input
  }
  child.stdin = stdin
  return child
}

/** A child whose stdout/stderr are real streams, as readline requires. */
function fakeStreamingChild() {
  const child = new EventEmitter() as EventEmitter & {
    stdout: Readable
    stderr: Readable
  }
  child.stdout = new Readable({ read() {} })
  child.stderr = new Readable({ read() {} })
  return child
}

vi.mock("node:child_process", async (importOriginal) => {
  const actual = await importOriginal<typeof import("node:child_process")>()
  return {
    ...actual,
    execFile: vi.fn(),
    spawn: vi.fn(),
  }
})

describe("CliRunner", () => {
  let cli: CliRunner
  let state: DaemonState
  let jobs: WorkspaceJobs

  function registerAgentTasks() {
    registerAgentTaskIpc(
      cli,
      { refresh: async () => {} } as AgentTaskMonitor,
      state,
      jobs,
    )
  }

  beforeEach(() => {
    vi.clearAllMocks()
    analyticsId.value = "test-id"
    cli = new CliRunner("/usr/local/bin/devsy")
    state = new DaemonState()
    jobs = new WorkspaceJobs()
  })

  async function spawnedEnv(
    runner: CliRunner = new CliRunner("/usr/local/bin/devsy"),
    options: { env?: NodeJS.ProcessEnv } = {},
  ): Promise<NodeJS.ProcessEnv> {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(null, { stdout: "[]", stderr: "" }),
    )
    await runner.run(["provider", "list"], options)
    return mock.mock.calls[0][2].env
  }

  it("passes the analytics id to the CLI", async () => {
    expect((await spawnedEnv()).DEVSY_TELEMETRY_DISTINCT_ID).toBe("test-id")
  })

  it("omits the analytics id, even an inherited one, when opted out", async () => {
    analyticsId.value = ""
    vi.stubEnv("DEVSY_TELEMETRY_DISTINCT_ID", "inherited-id")
    try {
      const env = await spawnedEnv()
      expect("DEVSY_TELEMETRY_DISTINCT_ID" in env).toBe(false)
    } finally {
      vi.unstubAllEnvs()
    }
  })

  it("drops the identifier and carries the opt-out when it is set after the runner exists", async () => {
    const runner = new CliRunner("/usr/local/bin/devsy")
    vi.stubEnv("DO_NOT_TRACK", "1")
    try {
      const env = await spawnedEnv(runner)
      expect("DEVSY_TELEMETRY_DISTINCT_ID" in env).toBe(false)
      expect(env.DO_NOT_TRACK).toBe("1")
    } finally {
      vi.unstubAllEnvs()
    }
  })

  it("drops an identifier passed as an invocation override when opted out", async () => {
    vi.stubEnv("DEVSY_DISABLE_TELEMETRY", "true")
    try {
      const env = await spawnedEnv(undefined, {
        env: { DEVSY_TELEMETRY_DISTINCT_ID: "override-id" },
      })
      expect("DEVSY_TELEMETRY_DISTINCT_ID" in env).toBe(false)
      expect(env.DEVSY_DISABLE_TELEMETRY).toBe("true")
    } finally {
      vi.unstubAllEnvs()
    }
  })

  it("passes standard user-local tools ahead of inherited shims on macOS", async () => {
    const inheritedPath = "/fixture/mise/shims:/usr/bin:/bin"
    vi.stubEnv("PATH", inheritedPath)
    try {
      const runner = new CliRunner("/usr/local/bin/devsy")
      const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      mock.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
          callback(null, { stdout: "[]", stderr: "" }),
      )
      await runner.run(["provider", "list"])
      const path = mock.mock.calls[0][2].env.PATH as string
      if (process.platform === "darwin") {
        const directories = path.split(":")
        const userBin = join(homedir(), ".local", "bin")
        expect(directories).toContain(userBin)
        expect(directories.indexOf(userBin)).toBeLessThan(
          directories.indexOf("/fixture/mise/shims"),
        )
      } else {
        expect(path).toBe(inheritedPath)
      }
      expect(process.env.PATH).toBe(inheritedPath)
    } finally {
      vi.unstubAllEnvs()
    }
  })

  it("scopes session credentials and strips inherited unlock environment from env commands", async () => {
    vi.stubEnv("DEVSY_SECRETS_PASSPHRASE", "inherited-passphrase")
    vi.stubEnv("DEVSY_SECRETS_PASSPHRASE_FILE", "/private/passphrase")
    try {
      cli = new CliRunner("/usr/local/bin/devsy")
      cli.setSessionPassphrase("session-passphrase")
      const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      mock.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
          callback(null, { stdout: "[]", stderr: "" }),
      )
      await cli.run(["secret", "list"])
      await cli.run(["env", "list"], {
        env: { DEVSY_SECRETS_PASSPHRASE: "explicit-env" },
      })
      await cli.run(["workspace", "list"])
      await cli.run(["context", "delete", "old-context"])
      await cli.runRaw([
        "--context",
        "secret",
        "env",
        "set",
        "workspace",
        "--value",
        "up",
      ])
      expect(mock.mock.calls[0][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
        "session-passphrase",
      )
      expect(mock.mock.calls[3][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
        "session-passphrase",
      )
      for (const call of [...mock.mock.calls.slice(1, 3), mock.mock.calls[4]]) {
        expect(call[2].env.DEVSY_SECRETS_PASSPHRASE).toBeUndefined()
        expect(call[2].env.DEVSY_SECRETS_PASSPHRASE_FILE).toBeUndefined()
      }
      expect(process.env.DEVSY_SECRETS_PASSPHRASE).toBe("inherited-passphrase")
      cli.setSessionPassphrase(undefined)
      expect(cli.hasSessionPassphrase()).toBe(false)
    } finally {
      vi.unstubAllEnvs()
    }
  })

  it("prefers an invocation credential over the session without changing either source", async () => {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(null, { stdout: "", stderr: "" }),
    )
    cli.setSessionPassphrase("session-private")
    const env = { DEVSY_SECRETS_PASSPHRASE: "explicit-private" }
    await cli.runRaw(["secret", "protection", "remove-passphrase"], { env })
    expect(mock.mock.calls[0][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
      "explicit-private",
    )
    expect(mock.mock.calls[0][1]).not.toContain("explicit-private")
    expect(env.DEVSY_SECRETS_PASSPHRASE).toBe("explicit-private")
    await cli.runRaw(["secret", "list"])
    expect(mock.mock.calls[1][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
      "session-private",
    )
  })

  it("raises the stdout cap of run() only when asked to", async () => {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(null, { stdout: "{}", stderr: "" }),
    )

    await cli.run(["provider", "list"])
    await cli.run(["provider", "icon", "harvester"], { maxBuffer: 4096 })

    expect(mock.mock.calls[0][2]).not.toHaveProperty("maxBuffer")
    expect(mock.mock.calls[1][2].maxBuffer).toBe(4096)
  })

  it.each(["run", "runRaw"] as const)(
    "%s preserves unlock errors without invoking the handler when prompting is disabled",
    async (method) => {
      const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      mock.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
          callback(
            Object.assign(new Error("failed"), {
              stderr: JSON.stringify({
                kind: "error",
                outcome: "error",
                code: "unlock_required",
                message: "Unlock required",
              }),
            }),
            { stdout: "", stderr: "" },
          ),
      )
      const unlock = vi.fn(async () => "private")
      cli.setUnlockHandler(unlock)
      await expect(
        cli[method](["secret", "protection", "remember"], {
          allowUnlockPrompt: false,
        }),
      ).rejects.toMatchObject({ cliError: { code: "unlock_required" } })
      expect(mock).toHaveBeenCalledOnce()
      expect(unlock).not.toHaveBeenCalled()
    },
  )

  it.each(["unlock_required", "unlock_failed"])(
    "stdin protection preserves session state on %s and never opens a global prompt",
    async (code) => {
      const child = fakeChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)
      const unlock = vi.fn(async () => "private")
      cli.setUnlockHandler(unlock)
      cli.setSessionPassphrase("session-private")
      const operation = cli.runRawStdin(
        ["secret", "protection", "change-passphrase", "--stdin"],
        "new-private",
        {
          allowUnlockPrompt: false,
          env: { DEVSY_SECRETS_PASSPHRASE: "old-private" },
        },
      )
      const rejected = expect(operation).rejects.toMatchObject({
        cliError: {
          code,
          message: "Failed *** with ***",
          hint: "***",
          context: { "***": "***" },
        },
      })
      await vi.waitFor(() => expect(mockSpawn).toHaveBeenCalledOnce())
      child.stderr.emit(
        "data",
        JSON.stringify({
          kind: "error",
          outcome: "error",
          code,
          message: "Failed old-private with new-private",
          hint: "old-private",
          context: { "new-private": "old-private" },
        }),
      )
      child.emit("close", 1)
      await rejected
      expect(unlock).not.toHaveBeenCalled()
      expect(cli.hasSessionPassphrase()).toBe(true)
      expect(mockSpawn.mock.calls[0][1]).not.toContain("old-private")
      expect(mockSpawn.mock.calls[0][1]).not.toContain("new-private")
      expect(child.stdin.written).toBe("new-private")
    },
  )

  it("prompts on a structured unlock requirement and retries exactly once without leaking credentials", async () => {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    let attempts = 0
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
        attempts++
        const code = attempts === 1 ? "unlock_required" : "unlock_failed"
        callback(
          Object.assign(new Error("failed"), {
            stderr: JSON.stringify({
              kind: "error",
              outcome: "error",
              code,
              message:
                attempts === 1
                  ? "Unlock required"
                  : "Unable to unlock session-private",
            }),
          }),
          { stdout: "", stderr: "" },
        )
      },
    )
    const unlock = vi.fn(async () => "session-private")
    cli.setUnlockHandler(unlock)
    await expect(cli.runRaw(["secret", "delete", "TOKEN"])).rejects.toThrow(
      "Unable to unlock ***",
    )
    expect(mock).toHaveBeenCalledTimes(2)
    expect(unlock).toHaveBeenCalledOnce()
    expect(cli.hasSessionPassphrase()).toBe(false)
    expect(mock.mock.calls[1][1]).not.toContain("session-private")
    expect(mock.mock.calls[1][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
      "session-private",
    )
  })

  it.each(["run", "runRaw"] as const)(
    "does not prompt or retry replayed task errors through %s",
    async (method) => {
      const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      mock.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          callback(
            Object.assign(new Error("failed"), {
              stderr: JSON.stringify({
                kind: "error",
                outcome: "error",
                code: "unlock_required",
                message: "Recorded task requires unlock",
              }),
            }),
            { stdout: "", stderr: "" },
          )
        },
      )
      const unlock = vi.fn(async () => "session-private")
      cli.setUnlockHandler(unlock)
      await expect(
        cli[method]([
          "--context",
          "secret",
          "workspace",
          "operation",
          "status",
          "old-task",
        ]),
      ).rejects.toMatchObject({
        cliError: {
          code: "unlock_required",
          message: "Recorded task requires unlock",
        },
      })
      expect(mock).toHaveBeenCalledOnce()
      expect(unlock).not.toHaveBeenCalled()
    },
  )

  it("does not prompt or retry nonsecret stdin commands on unlock_required", async () => {
    const child = fakeChild()
    const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
    mockSpawn.mockReturnValue(child)
    const unlock = vi.fn(async () => "session-private")
    cli.setUnlockHandler(unlock)
    const promise = cli.runRawStdin(
      ["env", "set", "VALUE", "--stdin"],
      "plaintext-value",
    )
    const rejected = expect(promise).rejects.toMatchObject({
      cliError: { code: "unlock_required" },
    })
    await vi.waitFor(() => expect(mockSpawn).toHaveBeenCalledOnce())
    child.stderr.emit(
      "data",
      JSON.stringify({
        kind: "error",
        outcome: "error",
        code: "unlock_required",
        message: "Unlock required",
      }),
    )
    child.emit("close", 1)
    await rejected
    expect(mockSpawn).toHaveBeenCalledOnce()
    expect(unlock).not.toHaveBeenCalled()
    expect(child.stdin.written).toBe("plaintext-value")
  })

  it("passes the configured level without overriding explicit CLI levels", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    mockExecFile.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
        callback(null, { stdout: "{}", stderr: "" })
      },
    )
    cli.setDiagnosticLogLevel("debug")
    await cli.run(["workspace", "list"])
    expect(mockExecFile.mock.calls[0][1]).toContain("--log-level")
    expect(mockExecFile.mock.calls[0][1]).toContain("debug")
    await cli.run(["--log-level", "error", "workspace", "list"])
    const explicitArgs = mockExecFile.mock.calls[1][1] as string[]
    expect(explicitArgs.filter((arg) => arg === "--log-level")).toHaveLength(1)
    expect(explicitArgs).toContain("error")
  })

  it("owns protocol defaults and preserves explicit protocol arguments", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    mockExecFile.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
        callback(null, { stdout: "{}", stderr: "" })
      },
    )
    await cli.run(["workspace", "list", "--log-format", "text"])
    const args = mockExecFile.mock.calls[0][1] as string[]
    expect(args).toContain("--result-format")
    expect(args).toContain("json")
    expect(args).toContain("--log-format")
    expect(args).toContain("text")
    expect(args.filter((arg) => arg === "--result-format")).toHaveLength(1)
    expect(args.filter((arg) => arg === "--log-format")).toHaveLength(1)
  })

  it("passes a dash-prefixed agent answer verbatim as the final positional argument", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    mockExecFile.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(null, { stdout: "", stderr: "" }),
    )
    registerAgentTasks()
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([channel]) => channel === "agent_task_answer")?.[1]
    const text = `--log-format=text  ${"x".repeat(301)}`
    await handler?.({} as never, {
      workspace: "api",
      name: "health",
      questionId: "question",
      text,
    })

    const args = mockExecFile.mock.calls[0][1] as string[]
    const separator = args.indexOf("--")
    expect(args.slice(separator)).toEqual(["--", "api", text])
    expect(args.slice(0, separator)).toEqual(
      expect.arrayContaining([
        "--name=health",
        "--question-id=question",
        "--log-format",
        "--log-level",
      ]),
    )
  })

  const guardedRequest = {
    workspace: "api",
    name: "health",
    agent: "custom=my-agent",
    task: "Add health",
    setup: {
      context: "profile",
      workspaceUid: "workspace-1",
      runId: "11111111-1111-4111-8111-111111111111",
    },
  }
  const runningWorkspace = {
    id: "api",
    uid: "workspace-1",
    context: "profile",
    status: "Running",
  }

  function invokeAgentStart(request: unknown) {
    registerAgentTasks()
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([channel]) => channel === "agent_task_start")?.[1]
    if (!handler) throw new Error("Agent start is unavailable")
    return handler({} as never, request)
  }

  it.each([
    {
      name: "an invalid run",
      setup: { ...guardedRequest.setup, runId: "latest" },
    },
    {
      name: "a missing UID",
      setup: { ...guardedRequest.setup, workspaceUid: undefined },
    },
    {
      name: "a changed UID",
      workspace: { ...runningWorkspace, uid: "replacement" },
    },
    { name: "a different active context", active: "other" },
    {
      name: "a different workspace context",
      workspace: { ...runningWorkspace, context: "other" },
    },
    {
      name: "stale status",
      workspace: { ...runningWorkspace, statusError: "Status unavailable" },
    },
    {
      name: "a stopped workspace",
      workspace: { ...runningWorkspace, status: "Stopped" },
    },
    { name: "a pending operation", pending: true },
  ])(
    "does not launch with $name",
    async ({ setup, workspace, active, pending }) => {
      state.updateContexts([], active ?? "profile")
      state.updateWorkspaces([workspace ?? runningWorkspace])
      if (pending) jobs.start("api", "rebuilding", "rebuild")
      await expect(
        invokeAgentStart({
          ...guardedRequest,
          setup: setup ?? guardedRequest.setup,
        }),
      ).rejects.toThrow()
      expect(execFile).not.toHaveBeenCalled()
    },
  )

  it.each([
    { name: "accepted", refused: false, guarded: true },
    { name: "refused", refused: true, guarded: true },
    { name: "unguarded", refused: false, guarded: false },
  ])(
    "starts exactly once for a $name request",
    async ({ refused, guarded }) => {
      const exec = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      exec.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
          callback(refused ? new Error("Required setup did not pass") : null, {
            stdout: "",
            stderr: "",
          }),
      )
      state.updateContexts([], "profile")
      state.updateWorkspaces([runningWorkspace])
      const start = invokeAgentStart({
        ...guardedRequest,
        setup: guarded ? guardedRequest.setup : undefined,
      })
      if (refused) await expect(start).rejects.toThrow()
      else await start
      expect(exec).toHaveBeenCalledTimes(1)
      const args = exec.mock.calls[0][1] as string[]
      expect(args).toContain("--waiting-exit=3")
      expect(args.filter((arg) => arg.startsWith("--require-setup"))).toEqual(
        guarded ? [`--require-setup=${guardedRequest.setup.runId}`] : [],
      )
      const index = args.indexOf("--context")
      expect(index === -1 ? undefined : args[index + 1]).toBe(
        guarded ? "profile" : undefined,
      )
    },
  )

  it.each(["keep", "discard"])(
    "requires a review id and forwards it to %s",
    async (verb) => {
      const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
      mock.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
          callback(null, { stdout: "{}", stderr: "" }),
      )
      registerAgentTasks()
      const handler = vi
        .mocked(ipcMain.handle)
        .mock.calls.find(([channel]) => channel === `agent_task_${verb}`)?.[1]
      await expect(
        handler?.({} as never, { workspace: "api", name: "review" }),
      ).rejects.toThrow("Review")
      expect(mock).not.toHaveBeenCalled()
      await handler?.({} as never, {
        workspace: "api",
        name: "review",
        reviewId: "snapshot",
      })
      expect(mock.mock.calls[0][1]).toEqual(
        expect.arrayContaining([
          "agent",
          verb,
          "api",
          "review",
          "--review-id=snapshot",
        ]),
      )
    },
  )

  it("does not retry discard without a review id when the helper rejects it", async () => {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(new Error("unknown flag: --review-id") as never, {
          stdout: "",
          stderr: "unknown flag",
        }),
    )
    registerAgentTasks()
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([channel]) => channel === "agent_task_discard")?.[1]
    await expect(
      handler?.({} as never, {
        workspace: "api",
        name: "review",
        reviewId: "snapshot",
      }),
    ).rejects.toThrow()
    expect(mock).toHaveBeenCalledTimes(1)
    expect(mock.mock.calls[0][1]).toContain("--review-id=snapshot")
  })

  it("requests a structured agent review", async () => {
    const mock = vi.mocked(execFile) as unknown as ReturnType<typeof vi.fn>
    mock.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) =>
        callback(null, {
          stdout: '{"state":{},"id":"snapshot","diff":"change"}',
          stderr: "",
        }),
    )
    registerAgentTasks()
    const handler = vi
      .mocked(ipcMain.handle)
      .mock.calls.find(([channel]) => channel === "agent_task_review")?.[1]
    expect(
      await handler?.({} as never, { workspace: "api", name: "review" }),
    ).toMatchObject({ id: "snapshot", diff: "change" })
    expect(mock.mock.calls[0][1]).toEqual(
      expect.arrayContaining([
        "agent",
        "review",
        "api",
        "review",
        "--result-format",
        "json",
      ]),
    )
  })

  it("rejects non-JSON result formats on run before executing", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    await expect(
      cli.run(["workspace", "list", "--result-format=plain"]),
    ).rejects.toThrow("Use runRaw() for non-JSON output")
    expect(mockExecFile).not.toHaveBeenCalled()
  })

  it("recognizes an explicit log-format argument", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    mockExecFile.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
        callback(null, { stdout: "{}", stderr: "" })
      },
    )
    await cli.run(["workspace", "list", "--log-format=logfmt"])
    const args = mockExecFile.mock.calls[0][1] as string[]
    expect(args).toContain("--log-format=logfmt")
    expect(args.filter((arg) => arg === "--log-format")).toHaveLength(0)
  })

  it("defaults desktop-launched CLI diagnostics to info", async () => {
    const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
      typeof vi.fn
    >
    mockExecFile.mockImplementation(
      (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
        callback(null, { stdout: "{}", stderr: "" })
      },
    )
    await cli.run(["workspace", "list"])
    expect(mockExecFile.mock.calls[0][1]).toContain("info")
  })

  describe("run", () => {
    it("parses JSON stdout and returns typed result", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          callback(null, { stdout: '[{"id":"ws-1"}]', stderr: "" })
        },
      )

      const result = await cli.run<{ id: string }[]>([
        "workspace",
        "list",
        "--skip-platform",
      ])
      expect(result).toEqual([{ id: "ws-1" }])
      expect(mockExecFile).toHaveBeenCalledWith(
        "/usr/local/bin/devsy",
        [
          "workspace",
          "list",
          "--skip-platform",
          "--log-level",
          "info",
          "--result-format",
          "json",
          "--log-format",
          "json",
        ],
        expect.objectContaining({ env: expect.any(Object) }),
        expect.any(Function),
      )
    })

    it("parses the final result after structured status NDJSON", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          callback(null, {
            stdout:
              '{"kind":"status","schemaVersion":1,"phase":"building_image","state":"started"}\n' +
              '{"kind":"status","schemaVersion":1,"phase":"building_image","state":"succeeded","durationMs":12}\n' +
              '{"id":"ws-1"}\n',
            stderr: "",
          })
        },
      )

      await expect(
        cli.run<{ id: string }>(["workspace", "list"]),
      ).resolves.toEqual({ id: "ws-1" })
    })

    it("throws on non-zero exit code with stripped ANSI stderr", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          const error = new Error("Command failed") as Error & {
            code: number
            stderr: string
          }
          error.code = 1
          error.stderr = "\x1b[31mError: workspace not found\x1b[0m"
          callback(error, { stdout: "", stderr: error.stderr })
        },
      )

      await expect(cli.run(["workspace", "list"])).rejects.toThrow(
        "workspace not found",
      )
    })

    it("extracts cliError from a zap JSON stderr line and attaches it to the thrown Error", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      const cliErrorPayload = {
        code: "RATE_LIMITED",
        message:
          "Rate limited by an upstream API. Wait and retry, or authenticate for a higher limit.",
      }
      const stderrLine = JSON.stringify({
        level: "error",
        ts: "2026-05-25T06:02:47.423-0500",
        msg: cliErrorPayload.message,
        cliError: cliErrorPayload,
      })
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          const error = new Error("Command failed") as Error & {
            code: number
            stderr: string
          }
          error.code = 1
          error.stderr = `noise before\n${stderrLine}\n`
          callback(error, { stdout: "", stderr: error.stderr })
        },
      )

      const rejection = await cli
        .run<never>(["provider", "set", "aws"])
        .catch((e) => e as Error & { cliError?: typeof cliErrorPayload })
      expect(rejection).toBeInstanceOf(Error)
      expect(rejection.cliError).toEqual(cliErrorPayload)
      expect(rejection.message).toBe(cliErrorPayload.message)
    })

    it("extracts a direct error envelope independently of diagnostic level", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      const envelope = {
        kind: "error",
        outcome: "error",
        code: "BROKEN",
        message: "failure",
        hint: "retry",
      }
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          const error = new Error("Command failed") as Error & {
            code: number
            stderr: string
          }
          error.code = 1
          error.stderr = JSON.stringify(envelope)
          callback(error, { stdout: "", stderr: error.stderr })
        },
      )
      cli.setDiagnosticLogLevel("error")
      const rejection = await cli
        .run<never>(["workspace", "up", "."])
        .catch((e) => e as Error & { cliError?: unknown })
      expect(rejection.message).toBe("failure")
      expect(rejection.cliError).toEqual({
        code: "BROKEN",
        message: "failure",
        hint: "retry",
        context: undefined,
      })
    })
  })

  describe("runRaw", () => {
    it("returns raw stdout string", async () => {
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          callback(null, { stdout: "v0.6.0-dev\n", stderr: "" })
        },
      )

      const result = await cli.runRaw(["--version"])
      expect(result).toBe("v0.6.0-dev\n")
    })
  })

  describe("runRawStdin", () => {
    it("writes the value to the child's stdin and resolves with stdout", async () => {
      const child = fakeChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)

      const promise = cli.runRawStdin(
        ["secret", "set", "FOO", "--stdin"],
        "bar",
      )
      await vi.waitFor(() => expect(mockSpawn).toHaveBeenCalled())

      // Regression guard: execFile's async { input } is a no-op, so the value must
      // reach stdin via spawn or the CLI blocks forever and the desktop hangs.
      expect(child.stdin.written).toBe("bar")

      child.stdout.emit("data", "ok\n")
      child.emit("close", 0)

      await expect(promise).resolves.toBe("ok\n")
      expect(mockSpawn).toHaveBeenCalledWith(
        "/usr/local/bin/devsy",
        [
          "secret",
          "set",
          "FOO",
          "--stdin",
          "--log-level",
          "info",
          "--log-format",
          "json",
        ],
        expect.objectContaining({ env: expect.any(Object) }),
      )
    })

    it("rejects with stderr on non-zero exit", async () => {
      const child = fakeChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)

      const promise = cli.runRawStdin(["secret", "set", "BAD", "--stdin"], "x")
      await vi.waitFor(() => expect(mockSpawn).toHaveBeenCalled())
      child.stderr.emit("data", "boom")
      child.emit("close", 1)

      await expect(promise).rejects.toThrow(/boom|exit code 1/)
    })
  })

  describe("constructor with .cjs binary", () => {
    it("runs .cjs files through node from PATH", async () => {
      const jsCli = new CliRunner("/tmp/mock.cjs")
      const mockExecFile = vi.mocked(execFile) as unknown as ReturnType<
        typeof vi.fn
      >
      mockExecFile.mockImplementation(
        (_cmd: string, _args: string[], _opts: unknown, callback: ExecCb) => {
          callback(null, { stdout: "[]", stderr: "" })
        },
      )

      await jsCli.run(["list"])
      expect(mockExecFile).toHaveBeenCalledWith(
        "node",
        [
          "/tmp/mock.cjs",
          "list",
          "--log-level",
          "info",
          "--result-format",
          "json",
          "--log-format",
          "json",
        ],
        expect.objectContaining({ env: expect.any(Object) }),
        expect.any(Function),
      )
    })
  })

  describe("runStreaming", () => {
    it.each(["logs", "get"])(
      "preserves replayed unlock errors in streaming task %s without prompting or retrying",
      async (operation) => {
        const child = fakeStreamingChild()
        const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<
          typeof vi.fn
        >
        mockSpawn.mockReturnValue(child)
        const unlock = vi.fn(async () => "session-private")
        cli.setUnlockHandler(unlock)
        const onLine = vi.fn()
        const onExit = vi.fn()
        await cli.runStreaming(
          ["workspace", "operation", operation, "old-task"],
          onLine,
          onExit,
        )
        const envelope = JSON.stringify({
          kind: "error",
          outcome: "error",
          code: "unlock_required",
          message: "Recorded task requires unlock",
        })
        child.stdout.push(`${envelope}\n`)
        child.stderr.push(`${envelope}\n`)
        await vi.waitFor(() => expect(onLine).toHaveBeenCalledTimes(2))
        expect(onLine).toHaveBeenCalledWith(envelope, "stdout")
        expect(onLine).toHaveBeenCalledWith(
          envelope,
          "stderr",
          expect.objectContaining({
            cliError: expect.objectContaining({ code: "unlock_required" }),
          }),
        )
        child.emit("close", 1)
        expect(onExit).toHaveBeenCalledExactlyOnceWith(
          1,
          expect.objectContaining({ code: "unlock_required" }),
        )
        expect(mockSpawn).toHaveBeenCalledOnce()
        expect(unlock).not.toHaveBeenCalled()
      },
    )

    it("redacts scoped credentials before delivering stdout, stderr, and structured errors", async () => {
      const child = fakeStreamingChild()
      vi.mocked(spawn).mockReturnValue(
        child as unknown as ReturnType<typeof spawn>,
      )
      cli.setSessionPassphrase("private-session-value")
      const onLine = vi.fn()
      const onExit = vi.fn()
      await cli.runStreaming(["workspace", "up", "."], onLine, onExit)
      child.stdout.push("echo private-session-value\n")
      child.stderr.push(
        `${JSON.stringify({ kind: "error", outcome: "error", code: "unlock_failed", message: "failed private-session-value" })}\n`,
      )
      await vi.waitFor(() => expect(onLine).toHaveBeenCalledTimes(2))
      child.emit("close", 1)
      expect(JSON.stringify(onLine.mock.calls)).not.toContain(
        "private-session-value",
      )
      expect(JSON.stringify(onExit.mock.calls)).not.toContain(
        "private-session-value",
      )
      expect(cli.hasSessionPassphrase()).toBe(false)
    })

    it("keeps streaming jobs active while unlocking and reports only the retry result", async () => {
      const first = fakeStreamingChild()
      const second = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValueOnce(first).mockReturnValueOnce(second)
      let unlock!: (value: string | undefined) => void
      cli.setUnlockHandler(
        () =>
          new Promise((resolve) => {
            unlock = resolve
          }),
      )
      const onLine = vi.fn()
      const onExit = vi.fn()
      await cli.runStreaming(
        ["workspace", "up", "."],
        onLine,
        onExit,
        "workspace-one",
      )
      first.stderr.push(
        `${JSON.stringify({ kind: "error", outcome: "error", code: "unlock_required", message: "Unlock required" })}\n`,
      )
      await new Promise((resolve) => setImmediate(resolve))
      first.emit("close", 1)
      await vi.waitFor(() => expect(unlock).toBeDefined())
      expect(onLine).not.toHaveBeenCalled()
      expect(onExit).not.toHaveBeenCalled()
      unlock("private-session")
      await vi.waitFor(() => expect(mockSpawn).toHaveBeenCalledTimes(2))
      second.stdout.push("workspace ready\n")
      await vi.waitFor(() => expect(onLine).toHaveBeenCalledOnce())
      second.emit("close", 0)
      expect(onExit).toHaveBeenCalledExactlyOnceWith(0, undefined)
      expect(mockSpawn.mock.calls[1][2].env.DEVSY_SECRETS_PASSPHRASE).toBe(
        "private-session",
      )
    })

    it("does not restart a workspace cancelled while the unlock dialog is pending", async () => {
      const first = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(first)
      let unlock!: (value: string | undefined) => void
      cli.setUnlockHandler(
        () =>
          new Promise((resolve) => {
            unlock = resolve
          }),
      )
      const onExit = vi.fn()
      await cli.runStreaming(
        ["workspace", "up", "."],
        () => undefined,
        onExit,
        "cancelled-workspace",
      )
      first.stderr.push(
        `${JSON.stringify({ kind: "error", outcome: "error", code: "unlock_required", message: "Unlock required" })}\n`,
      )
      await new Promise((resolve) => setImmediate(resolve))
      first.emit("close", 1)
      await vi.waitFor(() => expect(unlock).toBeDefined())
      await cli.cancelFor("cancelled-workspace")
      unlock("private-session")
      await vi.waitFor(() => expect(onExit).toHaveBeenCalledOnce())
      expect(mockSpawn).toHaveBeenCalledOnce()
    })

    it("keeps an old unlock retry cancelled when a new workspace stream starts", async () => {
      const first = fakeStreamingChild()
      const nextAction = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValueOnce(first).mockReturnValueOnce(nextAction)
      let unlock!: (value: string | undefined) => void
      cli.setUnlockHandler(
        () =>
          new Promise((resolve) => {
            unlock = resolve
          }),
      )

      const oldExit = vi.fn()
      await cli.runStreaming(
        ["workspace", "up", "workspace-id", "--recreate"],
        () => undefined,
        oldExit,
        "same-workspace",
      )
      first.stderr.push(
        `${JSON.stringify({ kind: "error", outcome: "error", code: "unlock_required", message: "Unlock required" })}\n`,
      )
      await new Promise((resolve) => setImmediate(resolve))
      first.emit("close", 1)
      await vi.waitFor(() => expect(unlock).toBeDefined())

      await cli.cancelFor("same-workspace")
      const newExit = vi.fn()
      await cli.runStreaming(
        ["workspace", "up", "workspace-id", "--reset"],
        () => undefined,
        newExit,
        "same-workspace",
      )
      unlock("private-session")

      await vi.waitFor(() => expect(oldExit).toHaveBeenCalledOnce())
      expect(mockSpawn).toHaveBeenCalledTimes(2)
      nextAction.emit("close", 0)
      expect(newExit).toHaveBeenCalledOnce()
    })

    it("does not spawn a queued unlock retry after workspace cancellation", async () => {
      const first = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(first)
      let unlock!: (value: string | undefined) => void
      cli.setUnlockHandler(
        () =>
          new Promise((resolve) => {
            unlock = resolve
          }),
      )
      const onExit = vi.fn()
      await cli.runStreaming(
        ["workspace", "up", "queued-workspace"],
        () => undefined,
        onExit,
        "queued-workspace",
      )
      first.stderr.push(
        `${JSON.stringify({ kind: "error", outcome: "error", code: "unlock_required", message: "Unlock required" })}\n`,
      )
      await new Promise((resolve) => setImmediate(resolve))
      first.emit("close", 1)
      await vi.waitFor(() => expect(unlock).toBeDefined())

      const internal = cli as unknown as {
        acquire: () => Promise<void>
        release: () => void
        queue: Array<() => void>
      }
      for (let i = 0; i < 50; i++) await internal.acquire()
      unlock("private-session")
      await vi.waitFor(() => expect(internal.queue).toHaveLength(1))

      await cli.cancelFor("queued-workspace")
      internal.release()
      await vi.waitFor(() => expect(onExit).toHaveBeenCalledOnce())
      expect(mockSpawn).toHaveBeenCalledOnce()

      for (let i = 0; i < 49; i++) internal.release()
    })

    it("reports an exit when the child fails to spawn", async () => {
      const child = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)

      const onExit = vi.fn()
      await cli.runStreaming(["provider", "init", "docker"], () => {}, onExit)
      child.emit("error", new Error("spawn ENOENT"))

      await vi.waitFor(() => expect(onExit).toHaveBeenCalledTimes(1))
      const [code, cliError] = onExit.mock.calls[0]
      expect(code).toBe(-1)
      expect(cliError?.message).toContain("spawn ENOENT")
    })

    it("reports the exit once when error and close both fire", async () => {
      const child = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)

      const onExit = vi.fn()
      await cli.runStreaming(["provider", "init", "docker"], () => {}, onExit)
      child.emit("error", new Error("boom"))
      child.emit("close", 1)

      await vi.waitFor(() => expect(onExit).toHaveBeenCalledTimes(1))
    })

    it("passes a direct error envelope to the exit callback", async () => {
      const child = fakeStreamingChild()
      const mockSpawn = vi.mocked(spawn) as unknown as ReturnType<typeof vi.fn>
      mockSpawn.mockReturnValue(child)

      const onExit = vi.fn()
      const onLine = vi.fn()
      await cli.runStreaming(["workspace", "up", "."], onLine, onExit)
      child.stderr.push(
        `${JSON.stringify({
          kind: "error",
          outcome: "error",
          code: "BROKEN",
          message: "build failed",
        })}\n`,
      )
      child.stderr.push(null)
      await vi.waitFor(() => expect(onLine).toHaveBeenCalledTimes(1))
      child.emit("close", 1)

      await vi.waitFor(() => expect(onExit).toHaveBeenCalledTimes(1))
      expect(onExit.mock.calls[0]).toEqual([
        1,
        {
          code: "BROKEN",
          message: "build failed",
          hint: undefined,
          context: undefined,
        },
      ])
    })
  })

  describe("stripAnsi", () => {
    it("removes ANSI escape sequences", () => {
      const result = CliRunner.stripAnsi(
        "\x1b[31mred\x1b[0m normal \x1b[1mbold\x1b[m",
      )
      expect(result).toBe("red normal bold")
    })
  })
})
