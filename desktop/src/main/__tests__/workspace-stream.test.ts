import type { ChildProcess } from "node:child_process"
import { EventEmitter } from "node:events"
import { PassThrough } from "node:stream"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  parseStreamEvent,
  type StreamEvent,
  WorkspaceStream,
} from "../workspace-stream.js"

function fakeChild() {
  const child = new EventEmitter() as ChildProcess
  Object.assign(child, {
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    stdin: new PassThrough(),
    kill: vi.fn(),
  })
  return child
}

describe("parseStreamEvent", () => {
  it("reads known events and ignores everything else", () => {
    expect(parseStreamEvent('{"kind":"synced","schemaVersion":1}')).toEqual({
      kind: "synced",
    })
    expect(
      parseStreamEvent(
        '{"kind":"workspace","schemaVersion":1,"workspace":{"id":"a","context":"team"}}',
      ),
    ).toMatchObject({ workspace: { id: "a", context: "team" } })
    for (const line of [
      "",
      "plain log",
      "null",
      '{"kind":"synced","schemaVersion":2}',
      '{"kind":"other","schemaVersion":1}',
      '{"kind":"agentTasks","schemaVersion":1,"workspace":"a","tasks":[]}',
      '{"kind":"workspaceRemoved","schemaVersion":1,"id":"a"}',
      '{"kind":"workspace","schemaVersion":1}',
    ])
      expect(parseStreamEvent(line)).toBeUndefined()
  })
})

describe("WorkspaceStream", () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it("reconnects with a growing delay and stops for good", () => {
    const children: ChildProcess[] = []
    const down = vi.fn()
    const stream = new WorkspaceStream(
      () => {
        const child = fakeChild()
        children.push(child)
        return child
      },
      { event: vi.fn(), down },
    )
    stream.start()
    children[0]?.emit("close", 1)
    children[0]?.emit("error", new Error("twice"))
    expect(down).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(1000)
    expect(children).toHaveLength(2)
    children[1]?.emit("close", 1)
    vi.advanceTimersByTime(1000)
    expect(children).toHaveLength(2)
    vi.advanceTimersByTime(1000)
    expect(children).toHaveLength(3)
    stream.stop()
    expect(children[2]?.kill).toHaveBeenCalledWith("SIGTERM")
    children[2]?.emit("close", null)
    vi.advanceTimersByTime(600_000)
    expect(children).toHaveLength(3)
  })

  it("delivers events from the current process only", async () => {
    vi.useRealTimers()
    const events: StreamEvent[] = []
    const children: ChildProcess[] = []
    const stream = new WorkspaceStream(
      () => {
        const child = fakeChild()
        children.push(child)
        return child
      },
      { event: (event) => events.push(event), down: vi.fn() },
    )
    stream.start()
    stream.restart()
    const synced = '{"kind":"synced","schemaVersion":1}\n'
    ;(children[0].stdout as PassThrough).write(synced)
    ;(children[1].stdout as PassThrough).write(synced)
    await new Promise((resolve) => setImmediate(resolve))
    expect(events).toEqual([{ kind: "synced" }])
    stream.stop()
  })
})
