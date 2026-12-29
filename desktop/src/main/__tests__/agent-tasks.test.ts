import { mkdtempSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { describe, expect, it, vi } from "vitest"
import {
  type AgentTask,
  agentTaskNotices,
  latestTasks,
  needsReview,
} from "../../shared/agent-tasks.js"
import { AgentTaskMonitor, mergeTasks } from "../agent-tasks.js"

const task = (over: Partial<AgentTask> = {}): AgentTask => ({
  workspace: "shop",
  name: "greet",
  task: "Greet",
  status: "running",
  turn: 1,
  started: "2026-01-01T00:00:00Z",
  files: 0,
  added: 0,
  removed: 0,
  ...over,
})

describe("agent task notices", () => {
  it("tells once when a running task stops", () => {
    const done = [task({ status: "done" })]
    expect(agentTaskNotices([task()], done, "all")).toEqual([
      { workspace: "shop", body: "shop: the agent finished (greet)" },
    ])
    expect(agentTaskNotices(done, done, "all")).toEqual([])
    expect(agentTaskNotices([], done, "all")).toEqual([])
  })

  it("tells about a follow-up that finished between two looks", () => {
    const before = [task({ status: "done" })]
    const after = [task({ status: "waiting", turn: 2 })]
    expect(agentTaskNotices(before, after, "all")).toHaveLength(1)
  })

  it("stays quiet only when notifications are off", () => {
    const done = [task({ status: "done" })]
    const waiting = [task({ status: "waiting" })]
    expect(agentTaskNotices([task()], done, "off")).toEqual([])
    expect(agentTaskNotices([task()], done, "failures")).toHaveLength(1)
    expect(agentTaskNotices([task()], waiting, "failures")).toHaveLength(1)
  })
})

describe("agent task list", () => {
  it("asks for review until the result is kept or discarded", () => {
    const done = task({ status: "done", files: 1 })
    expect(needsReview(done)).toBe(true)
    expect(needsReview({ ...done, kept: true })).toBe(false)
    expect(needsReview({ ...done, discarded: true })).toBe(false)
  })

  it("picks the newest task of a workspace", () => {
    const newer = task({ name: "b", started: "2026-01-02T00:00:00Z" })
    expect(latestTasks([newer, task()]).shop).toBe(newer)
  })

  it("keeps the last known state of a workspace it cannot reach", () => {
    const unreachable = { workspace: "shop", unreachable: "stopped" }
    expect(mergeTasks([task()], [unreachable as never])).toEqual([
      task({ stale: true }),
    ])
    expect(mergeTasks([task()], [])).toEqual([])
  })

  it("remembers tasks across restarts and notifies for what finished meanwhile", async () => {
    const file = join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json")
    const notify = vi.fn()
    const monitor = (reported: AgentTask[]) =>
      new AgentTaskMonitor({
        cli: { run: vi.fn(async () => reported) } as never,
        file,
        getLevel: () => "all",
        isAppFocused: () => false,
        notify,
        broadcast: vi.fn(),
      })
    const first = monitor([task()])
    first.stop()
    first.setContext("default")
    await first.refresh()
    const second = monitor([task({ status: "done" })])
    second.stop()
    second.setContext("default")
    await second.refresh()
    expect(notify).toHaveBeenCalledOnce()
  })
})

describe("failed task refresh", () => {
  it("warns on a cold failure and clears the warning on an empty retry", async () => {
    const run = vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue([])
    const broadcast = vi.fn()
    const monitor = new AgentTaskMonitor({
      cli: { run } as never,
      file: join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json"),
      getLevel: () => "off",
      isAppFocused: () => false,
      notify: vi.fn(),
      broadcast,
    })
    monitor.stop()
    monitor.setContext("default")
    await monitor.refresh()
    expect(monitor.snapshot()).toEqual({
      context: "default",
      tasks: [],
      refreshFailed: true,
    })
    expect(broadcast).toHaveBeenLastCalledWith(monitor.snapshot())
    await monitor.refresh()
    expect(monitor.snapshot()).toEqual({
      context: "default",
      tasks: [],
      refreshFailed: false,
    })
  })

  it("keeps saved tasks stale and preserves only workspaces covered by a concurrent stream", async () => {
    const file = join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json")
    const failure = Promise.withResolvers<AgentTask[]>()
    const notify = vi.fn()
    const deps = {
      cli: {
        run: vi.fn(async () => [task(), task({ workspace: "docs" })]),
      } as never,
      file,
      getLevel: () => "all" as const,
      isAppFocused: () => false,
      notify,
      broadcast: vi.fn(),
    }
    const first = new AgentTaskMonitor(deps)
    first.stop()
    first.setContext("default")
    await first.refresh()
    const second = new AgentTaskMonitor({
      ...deps,
      cli: { run: () => failure.promise } as never,
    })
    second.stop()
    second.setContext("default")
    expect(second.snapshot().tasks.every((entry) => entry.stale)).toBe(true)
    const polling = second.refresh()
    second.apply("default", "shop", [task({ status: "done" })])
    failure.reject(new Error("offline"))
    await polling
    expect(second.snapshot()).toMatchObject({
      refreshFailed: true,
      tasks: [
        { workspace: "docs", stale: true },
        { workspace: "shop", status: "done" },
      ],
    })
    second.apply("default", "shop", [task({ status: "done" })])
    expect(notify).toHaveBeenCalledOnce()
  })

  it("ignores a failed poll from the previous context", async () => {
    const failure = Promise.withResolvers<AgentTask[]>()
    const monitor = new AgentTaskMonitor({
      cli: { run: () => failure.promise } as never,
      file: join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json"),
      getLevel: () => "off",
      isAppFocused: () => false,
      notify: vi.fn(),
      broadcast: vi.fn(),
    })
    monitor.stop()
    monitor.setContext("a")
    monitor.apply("a", "shop", [task()])
    const polling = monitor.refresh()
    monitor.setContext("b")
    failure.reject(new Error("offline"))
    await polling
    expect(monitor.snapshot()).toEqual({ context: "b", tasks: [] })
  })
})

describe("streamed agent tasks", () => {
  it("does not retain or accept another context's tasks under the same workspace ID", async () => {
    let finishPoll!: (tasks: AgentTask[]) => void
    const monitor = new AgentTaskMonitor({
      cli: {
        run: () =>
          new Promise<AgentTask[]>((resolve) => {
            finishPoll = resolve
          }),
      } as never,
      file: join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json"),
      getLevel: () => "off",
      isAppFocused: () => false,
      notify: vi.fn(),
      broadcast: vi.fn(),
    })
    monitor.stop()
    monitor.setContext("a")
    monitor.apply("a", "shop", [task({ task: "Private to A" })])
    const polling = monitor.refresh()

    monitor.setContext("b")
    monitor.retain("b", ["shop"])
    monitor.apply("b", "shop", [
      { workspace: "shop", unreachable: "offline" } as never,
    ])
    monitor.apply("a", "shop", [task({ task: "Still private to A" })])
    finishPoll([task({ task: "Old poll from A" })])
    await polling
    expect(monitor.snapshot()).toEqual({ context: "b", tasks: [] })
  })

  it("keeps a newer stream result when an older poll finishes", async () => {
    let finishPoll!: (tasks: AgentTask[]) => void
    const run = vi.fn(
      () =>
        new Promise<AgentTask[]>((resolve) => {
          finishPoll = resolve
        }),
    )
    const monitor = new AgentTaskMonitor({
      cli: { run } as never,
      file: join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json"),
      getLevel: () => "off",
      isAppFocused: () => false,
      notify: vi.fn(),
      broadcast: vi.fn(),
    })
    monitor.stop()
    monitor.setContext("default")
    monitor.follow(true)
    const polling = monitor.refresh()
    monitor.apply("default", "shop", [task({ status: "done" })])
    const other = task({ workspace: "docs" })
    finishPoll([task(), other])
    await polling
    expect(latestTasks(monitor.snapshot().tasks)).toEqual({
      shop: task({ status: "done" }),
      docs: other,
    })
    monitor.stop()
  })

  it("applies one workspace at a time and stops asking on a timer", async () => {
    vi.useFakeTimers()
    const run = vi.fn(async () => [] as AgentTask[])
    const notify = vi.fn()
    const monitor = new AgentTaskMonitor({
      cli: { run } as never,
      file: join(mkdtempSync(join(tmpdir(), "tasks-")), "tasks.json"),
      getLevel: () => "all",
      isAppFocused: () => false,
      notify,
      broadcast: vi.fn(),
    })
    monitor.stop()
    monitor.setContext("default")
    monitor.follow(true)
    monitor.apply("default", "shop", [task()])
    monitor.apply("default", "docs", [task({ workspace: "docs" })])
    monitor.apply("default", "shop", [task({ status: "waiting" })])
    expect(notify).toHaveBeenCalledOnce()
    expect(monitor.snapshot().tasks).toHaveLength(2)

    monitor.apply("default", "shop", [
      { workspace: "shop", unreachable: "stopped" } as never,
    ])
    expect(
      monitor.snapshot().tasks.find((entry) => entry.workspace === "shop"),
    ).toMatchObject({ status: "waiting", stale: true })

    monitor.retain("default", ["docs"])
    monitor.forget("default", "docs")
    expect(monitor.snapshot().tasks).toEqual([])

    await vi.advanceTimersByTimeAsync(120_000)
    expect(run).not.toHaveBeenCalled()
    monitor.follow(false)
    monitor.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(run).toHaveBeenCalledOnce()
    monitor.stop()
    vi.useRealTimers()
  })
})
