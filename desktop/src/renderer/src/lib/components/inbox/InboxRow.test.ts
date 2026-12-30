import { cleanup, fireEvent, render, screen } from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/router.js", () => ({ goto: vi.fn() }))
vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskAnswer: vi.fn(),
  agentTaskOutput: vi.fn(),
}))

import { agentTaskAnswer, agentTaskOutput } from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import type { InboxItem } from "$lib/stores/inbox.js"
import type { AgentTask } from "$shared/agent-tasks.js"
import InboxRow from "./InboxRow.svelte"

const outputTask = {
  workspace: "api",
  name: "health",
  status: "running",
} as AgentTask

const item = {
  key: "task-api",
  group: "working",
  kind: "working",
  title: "api",
  detail: "Add a health endpoint",
  href: "/workspaces/api",
  action: "Open",
  task: outputTask,
} as InboxItem

describe("InboxRow output", () => {
  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it("follows new lines until the person scrolls up", async () => {
    vi.useFakeTimers()
    agentTasks.set({ tasks: [outputTask] })
    let lines = 1
    vi.mocked(agentTaskOutput).mockImplementation(async () =>
      "line\n".repeat(lines++),
    )
    render(InboxRow, { item })
    await fireEvent.click(screen.getByRole("button", { name: "Watch output" }))
    await vi.advanceTimersByTimeAsync(0)
    const output = screen.getByLabelText("Output of api")
    let height = 500
    Object.defineProperties(output, {
      scrollHeight: { get: () => height },
      clientHeight: { get: () => 100 },
    })

    await vi.advanceTimersByTimeAsync(3000)
    expect(output.scrollTop).toBe(500)

    output.scrollTop = 120
    output.dispatchEvent(new Event("scroll"))
    height = 600
    await vi.advanceTimersByTimeAsync(3000)
    expect(output.scrollTop).toBe(120)

    output.scrollTop = 500
    output.dispatchEvent(new Event("scroll"))
    height = 700
    await vi.advanceTimersByTimeAsync(3000)
    expect(output.scrollTop).toBe(700)
  })
})

describe("InboxRow question", () => {
  afterEach(cleanup)

  it("replies with the chosen option to the question shown", async () => {
    const question = {
      ...item,
      group: "waiting",
      kind: "question",
      detail: "Keep the old format?",
      workspace: { status: "Running" },
      task: {
        workspace: "api",
        name: "health",
        status: "waiting",
        questionId: "health-1",
        options: ["Keep it", "Drop it"],
      },
    } as InboxItem
    agentTasks.set({ tasks: [question.task as AgentTask] })
    render(InboxRow, { item: question })

    await fireEvent.click(screen.getByRole("button", { name: "Drop it" }))

    expect(agentTaskAnswer).toHaveBeenCalledWith(
      "api",
      "health",
      "Drop it",
      "health-1",
    )
  })
})
