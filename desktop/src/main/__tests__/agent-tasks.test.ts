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
    await first.refresh()
    first.stop()
    const second = monitor([task({ status: "done" })])
    await second.refresh()
    second.stop()
    expect(notify).toHaveBeenCalledOnce()
  })
})

describe("streamed agent tasks", () => {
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
    monitor.follow(true)
    monitor.apply("shop", [task()])
    monitor.apply("docs", [task({ workspace: "docs" })])
    monitor.apply("shop", [task({ status: "waiting" })])
    expect(notify).toHaveBeenCalledOnce()
    expect(monitor.snapshot().tasks).toHaveLength(2)

    monitor.apply("shop", [
      { workspace: "shop", unreachable: "stopped" } as never,
    ])
    expect(
      monitor.snapshot().tasks.find((entry) => entry.workspace === "shop"),
    ).toMatchObject({ status: "waiting", stale: true })

    monitor.retain(["docs"])
    monitor.forget("docs")
    expect(monitor.snapshot().tasks).toEqual([])

    await vi.advanceTimersByTimeAsync(120_000)
    expect(run).not.toHaveBeenCalled()
    monitor.follow(false)
    await vi.advanceTimersByTimeAsync(0)
    expect(run).toHaveBeenCalledOnce()
    monitor.stop()
    vi.useRealTimers()
  })
})
