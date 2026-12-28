import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/svelte"
import { afterEach, expect, it, vi } from "vitest"

vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskAnswer: vi.fn(),
  agentTaskRefresh: vi.fn(async () => {}),
}))

import { agentTaskAnswer } from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import type { AgentTask } from "$shared/agent-tasks.js"
import BackgroundAgents from "./BackgroundAgents.svelte"

afterEach(() => {
  cleanup()
  agentTasks.set({ tasks: [] })
})

it("waits for the running task before accepting an older task's choice", async () => {
  const waiting: AgentTask = {
    workspace: "api",
    name: "health",
    task: "Add a health endpoint",
    status: "waiting",
    turn: 1,
    started: "2026-01-01T00:00:00Z",
    question: "What should it be called?",
    questionId: "question",
    options: ["file  name"],
    files: 0,
    added: 0,
    removed: 0,
  }
  const running: AgentTask = {
    ...waiting,
    name: "newer",
    status: "running",
    started: "2026-01-02T00:00:00Z",
  }
  agentTasks.set({ tasks: [waiting, running] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })

  const choices = within(
    screen.getByRole("group", { name: "Choices for health" }),
  )
  const choice = choices.getByRole<HTMLButtonElement>("button", {
    name: "file name",
  })
  const send = screen.getByRole<HTMLButtonElement>("button", { name: "Send" })
  expect(choice.disabled).toBe(true)
  expect(send.disabled).toBe(true)

  agentTasks.set({ tasks: [waiting] })
  await vi.waitFor(() => {
    expect(choice.disabled).toBe(false)
    expect(send.disabled).toBe(false)
  })
  await fireEvent.click(choice)
  expect(agentTaskAnswer).toHaveBeenCalledWith(
    "api",
    "health",
    "file  name",
    "question",
  )
})
