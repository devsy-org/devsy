import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/svelte"
import { afterEach, expect, it, vi } from "vitest"

vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskAnswer: vi.fn(async () => {}),
  agentTaskReview: vi.fn(),
  agentTaskDiscard: vi.fn(async () => {}),
  agentTaskKeep: vi.fn(async () => {}),
  agentTaskRefresh: vi.fn(async () => {}),
  agentTaskResume: vi.fn(async () => {}),
  agentTaskStart: vi.fn(async () => {}),
  agentTaskStop: vi.fn(async () => {}),
}))

import {
  agentTaskAnswer,
  agentTaskDiscard,
  agentTaskKeep,
  agentTaskRefresh,
  agentTaskReview,
} from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import type { AgentTask } from "$shared/agent-tasks.js"
import BackgroundAgents from "./BackgroundAgents.svelte"

afterEach(() => {
  cleanup()
  agentTasks.set({ tasks: [] })
  vi.clearAllMocks()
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

const review: AgentTask = {
  workspace: "api",
  name: "review",
  task: "Review work",
  status: "done",
  turn: 1,
  started: "2026-01-01T00:00:00Z",
  files: 1,
  added: 1,
  removed: 0,
}

it("closes old confirmations and restores controls after refresh", async () => {
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Discard" })
        .disabled,
    ).toBe(false),
  )
  await fireEvent.click(screen.getByRole("button", { name: "Discard" }))
  expect(screen.getByRole("dialog")).toBeTruthy()
  agentTasks.set({ tasks: [{ ...review, stale: true }] })
  await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Keep changes" })
      .disabled,
  ).toBe(true)
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Discard" }).disabled,
  ).toBe(true)
  await fireEvent.click(screen.getByRole("button", { name: "Refresh" }))
  expect(agentTaskRefresh).toHaveBeenCalled()
  expect(agentTaskDiscard).not.toHaveBeenCalled()
  agentTasks.set({ tasks: [review] })
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Keep changes" })
        .disabled,
    ).toBe(true),
  )
})

it("requires a complete review and consumes its id when keeping", async () => {
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  const keep = screen.getByRole<HTMLButtonElement>("button", {
    name: "Keep changes",
  })
  expect(keep.disabled).toBe(true)
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() => expect(keep.disabled).toBe(false))
  await fireEvent.click(keep)
  expect(agentTaskKeep).toHaveBeenCalledWith("api", "review", "snapshot")
  expect(keep.disabled).toBe(true)
})

it("requires review again after discard is rejected", async () => {
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  vi.mocked(agentTaskDiscard).mockRejectedValueOnce(new Error("Review changed"))
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  const discard = screen.getByRole<HTMLButtonElement>("button", {
    name: "Discard",
  })
  expect(discard.disabled).toBe(true)
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() => expect(discard.disabled).toBe(false))
  await fireEvent.click(discard)
  await fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Discard" }),
  )
  await vi.waitFor(() =>
    expect(agentTaskDiscard).toHaveBeenCalledWith("api", "review", "snapshot"),
  )
  expect(discard.disabled).toBe(true)
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() => expect(discard.disabled).toBe(false))
})

it.each([
  { state: review, diff: "+partial" },
  { state: review, id: "id", diff: "x".repeat(200 * 1024 + 1) },
  { state: { ...review, turn: 2 }, id: "id", diff: "+changed" },
])("rejects incomplete or mismatched reviews", async (result) => {
  vi.mocked(agentTaskReview).mockResolvedValue(result)
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() => expect(agentTaskReview).toHaveBeenCalled())
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Keep changes" })
      .disabled,
  ).toBe(true)
  expect(agentTaskKeep).not.toHaveBeenCalled()
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Discard" }).disabled,
  ).toBe(true)
  expect(agentTaskDiscard).not.toHaveBeenCalled()
})

it("closes discard when newer work takes over the folder", async () => {
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Discard" })
        .disabled,
    ).toBe(false),
  )
  await fireEvent.click(screen.getByRole("button", { name: "Discard" }))
  expect(screen.getByRole("dialog")).toBeTruthy()
  const next: AgentTask = {
    ...review,
    name: "later",
    started: "2026-01-02T00:00:00Z",
    status: "running",
  }
  agentTasks.set({ tasks: [review, next] })
  await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(agentTaskDiscard).not.toHaveBeenCalled()
})

it("drops drafts when question identity or freshness changes", async () => {
  const waiting: AgentTask = {
    ...review,
    status: "waiting",
    question: "First?",
    questionId: "one",
    options: ["Yes"],
  }
  agentTasks.set({ tasks: [waiting] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.input(screen.getByLabelText("Answer for review"), {
    target: { value: "old answer" },
  })
  agentTasks.set({
    tasks: [{ ...waiting, questionId: "two", question: "Second?" }],
  })
  await vi.waitFor(() =>
    expect(
      screen.getByLabelText<HTMLInputElement>("Answer for review").value,
    ).toBe(""),
  )
  await fireEvent.input(screen.getByLabelText("Answer for review"), {
    target: { value: "new answer" },
  })
  agentTasks.set({
    tasks: [
      { ...waiting, questionId: "two", question: "Second?", stale: true },
    ],
  })
  await vi.waitFor(() =>
    expect(
      screen.getByLabelText<HTMLInputElement>("Answer for review").disabled,
    ).toBe(true),
  )
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Yes" }).disabled,
  ).toBe(true)
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Dismiss question" })
      .disabled,
  ).toBe(true)
  agentTasks.set({
    tasks: [{ ...waiting, questionId: "two", question: "Second?" }],
  })
  await vi.waitFor(() =>
    expect(
      screen.getByLabelText<HTMLInputElement>("Answer for review").value,
    ).toBe(""),
  )
  expect(agentTaskAnswer).not.toHaveBeenCalled()
})

it("drops late diffs when a task is replaced", async () => {
  const deferred = Promise.withResolvers<{
    state: AgentTask
    id: string
    diff: string
  }>()
  vi.mocked(agentTaskReview).mockReturnValue(deferred.promise)
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  agentTasks.set({ tasks: [{ ...review, turn: 2, task: "New turn" }] })
  await vi.waitFor(() => expect(screen.getByText("New turn")).toBeTruthy())
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Review changes" })
        .disabled,
    ).toBe(false),
  )
  deferred.resolve({ state: review, id: "snapshot", diff: "+old diff" })
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Review changes" })
        .disabled,
    ).toBe(false),
  )
  expect(screen.queryByText("+old diff")).toBeNull()
})

it("clears drafts and confirmations across workspace and context switches", async () => {
  const waiting: AgentTask = {
    ...review,
    status: "waiting",
    question: "First?",
    questionId: "one",
  }
  agentTasks.set({ context: "first", tasks: [waiting] })
  const view = render(BackgroundAgents, {
    props: { workspaceId: "api", context: "first", running: true, agents: [] },
  })
  await fireEvent.input(screen.getByLabelText("Answer for review"), {
    target: { value: "old answer" },
  })
  agentTasks.set({ context: "second", tasks: [waiting] })
  await view.rerender({ context: "second" })
  await vi.waitFor(() =>
    expect(
      screen.getByLabelText<HTMLInputElement>("Answer for review").value,
    ).toBe(""),
  )
  agentTasks.set({ context: "second", tasks: [review] })
  await vi.waitFor(() =>
    expect(screen.getByRole("button", { name: "Discard" })).toBeTruthy(),
  )
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Discard" })
        .disabled,
    ).toBe(false),
  )
  await fireEvent.click(screen.getByRole("button", { name: "Discard" }))
  agentTasks.set({
    context: "second",
    tasks: [{ ...review, workspace: "other" }],
  })
  await view.rerender({ workspaceId: "other" })
  await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(agentTaskDiscard).not.toHaveBeenCalled()
})

it("drops a deferred diff after stale recovery", async () => {
  const deferred = Promise.withResolvers<{
    state: AgentTask
    id: string
    diff: string
  }>()
  vi.mocked(agentTaskReview).mockReturnValue(deferred.promise)
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  agentTasks.set({ tasks: [{ ...review, stale: true }] })
  await vi.waitFor(() =>
    expect(screen.getByText(/last known state/)).toBeTruthy(),
  )
  agentTasks.set({ tasks: [review] })
  await vi.waitFor(() =>
    expect(screen.queryByText(/last known state/)).toBeNull(),
  )
  deferred.resolve({ state: review, id: "snapshot", diff: "+old diff" })
  await vi.waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Review changes" })
        .disabled,
    ).toBe(false),
  )
  expect(screen.queryByText("+old diff")).toBeNull()
})
