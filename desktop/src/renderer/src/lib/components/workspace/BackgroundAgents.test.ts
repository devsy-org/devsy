import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/svelte"
import { afterEach, expect, it, vi } from "vitest"
import "@testing-library/jest-dom/vitest"

vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskAnswer: vi.fn(async () => {}),
  agentTaskReview: vi.fn(),
  agentTaskDiscard: vi.fn(async () => {}),
  agentTaskKeep: vi.fn(async () => {}),
  agentTaskRefresh: vi.fn(async () => {}),
  agentTaskResume: vi.fn(async () => {}),
  agentTaskStart: vi.fn(async () => {}),
  agentTaskStop: vi.fn(async () => {}),
  workspaceLogRuns: vi.fn(),
}))

import {
  agentTaskAnswer,
  agentTaskDiscard,
  agentTaskKeep,
  agentTaskRefresh,
  agentTaskResume,
  agentTaskReview,
  agentTaskStart,
  agentTaskStop,
  workspaceLogRuns,
} from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import { activeContext } from "$lib/stores/contexts.js"
import type { AgentTask } from "$shared/agent-tasks.js"
import type { LogIndexResponse, LogRunSummary } from "$shared/workspace-logs.js"
import BackgroundAgents from "./BackgroundAgents.svelte"

afterEach(() => {
  cleanup()
  agentTasks.set({ tasks: [] })
  activeContext.set("")
  vi.clearAllMocks()
})

const retained: LogRunSummary = {
  runId: "11111111-1111-4111-8111-111111111111",
  context: "default",
  workspaceUid: "workspace-1",
  command: "up",
  createdAt: "2026-01-01T00:00:00Z",
  commandState: "succeeded",
  captureState: "partial",
}
const guardProps = {
  workspaceId: "api",
  workspaceUid: "workspace-1",
  context: "default",
  running: true,
  agents: [],
}

async function openGuardedDraft() {
  await fireEvent.click(screen.getByRole("button", { name: "New task" }))
  await fireEvent.input(screen.getByLabelText("Task", { exact: true }), {
    target: { value: "Add health" },
  })
  await fireEvent.input(screen.getByLabelText("Agent command"), {
    target: { value: "my-agent" },
  })
  await fireEvent.click(
    screen.getByRole("checkbox", { name: "Require a successful setup run" }),
  )
}

async function chooseRun(id: string) {
  const picker = await screen.findByRole("combobox", {
    name: "Retained setup run",
  })
  await fireEvent.change(picker, { target: { value: id } })
}

it("holds the selected guard and draft while start is pending and after a refusal", async () => {
  activeContext.set("default")
  const pending = Promise.withResolvers<void>()
  vi.mocked(agentTaskStart).mockReturnValueOnce(pending.promise)
  vi.mocked(workspaceLogRuns).mockResolvedValueOnce({
    schemaVersion: 1,
    hasMore: false,
    runs: [retained],
  })
  render(BackgroundAgents, { props: guardProps })
  await openGuardedDraft()
  const start = screen.getByRole<HTMLButtonElement>("button", {
    name: "Start task",
  })
  expect(start.disabled).toBe(true)
  await chooseRun(retained.runId)
  expect(start.disabled).toBe(false)
  await fireEvent.click(start)
  const form = screen.getByRole("form", { name: "New background task" })
  expect(start.disabled).toBe(true)
  expect(screen.getByLabelText("Retained setup run").matches(":disabled")).toBe(
    true,
  )
  expect(screen.getByRole("checkbox").matches(":disabled")).toBe(true)
  await fireEvent.submit(form)
  pending.reject(new Error("Setup not settled"))
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Setup not settled",
  )
  expect(screen.getByRole<HTMLInputElement>("checkbox").checked).toBe(true)
  expect(screen.getByRole<HTMLSelectElement>("combobox").value).toBe(
    retained.runId,
  )
  expect(agentTaskStart).toHaveBeenCalledTimes(1)
  expect(agentTaskStart).toHaveBeenCalledWith(
    expect.objectContaining({
      task: "Add health",
      setup: {
        runId: retained.runId,
        context: retained.context,
        workspaceUid: retained.workspaceUid,
      },
    }),
  )
})

it.each(["profile", "workspace", "uid"])(
  "discards an old run response after a %s switch",
  async (change) => {
    activeContext.set("default")
    const old = Promise.withResolvers<LogIndexResponse>()
    vi.mocked(workspaceLogRuns)
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce({ schemaVersion: 1, hasMore: false, runs: [] })
    const view = render(BackgroundAgents, { props: guardProps })
    await openGuardedDraft()
    await vi.waitFor(() => expect(workspaceLogRuns).toHaveBeenCalledTimes(1))
    if (change === "profile") {
      activeContext.set("other")
      await view.rerender({ context: "other" })
    } else if (change === "workspace")
      await view.rerender({ workspaceId: "other" })
    else await view.rerender({ workspaceUid: "replacement" })
    expect(
      screen.queryByRole("form", { name: "New background task" }),
    ).toBeNull()
    await openGuardedDraft()
    old.resolve({ schemaVersion: 1, hasMore: false, runs: [retained] })
    expect(
      await screen.findByText("No retained setup runs for this workspace."),
    ).toBeTruthy()
    expect(screen.queryByRole("combobox")).toBeNull()
    expect(workspaceLogRuns).toHaveBeenCalledTimes(2)
    const form = screen.getByRole("form", { name: "New background task" })
    await fireEvent.submit(form)
    expect(agentTaskStart).not.toHaveBeenCalled()
  },
)

it("finds older startup runs without offering other operations or workspace identities", async () => {
  activeContext.set("default")
  vi.mocked(workspaceLogRuns)
    .mockResolvedValueOnce({
      schemaVersion: 1,
      hasMore: true,
      nextCursor: "older",
      runs: [
        { ...retained, command: "build" },
        { ...retained, workspaceUid: "replacement" },
        { ...retained, context: "other" },
      ],
    })
    .mockResolvedValueOnce({
      schemaVersion: 1,
      hasMore: false,
      runs: [retained],
    })
  render(BackgroundAgents, { props: guardProps })
  await openGuardedDraft()
  expect(screen.queryByRole("combobox")).toBeNull()
  await fireEvent.click(
    await screen.findByRole("button", { name: "Load older runs" }),
  )
  const picker = await screen.findByRole<HTMLSelectElement>("combobox", {
    name: "Retained setup run",
  })
  expect(picker.value).toBe("")
  expect(Array.from(picker.options, ({ value }) => value)).toEqual([
    "",
    retained.runId,
  ])
  expect(workspaceLogRuns).toHaveBeenLastCalledWith({
    context: "default",
    workspaceUid: "workspace-1",
    workspaceId: "api",
    after: "older",
  })
})

it("requires a new explicit selection after a pending workspace operation", async () => {
  activeContext.set("default")
  const page = { schemaVersion: 1, hasMore: false, runs: [retained] }
  vi.mocked(workspaceLogRuns)
    .mockResolvedValueOnce(page)
    .mockResolvedValueOnce(page)
  const view = render(BackgroundAgents, { props: guardProps })
  await openGuardedDraft()
  await chooseRun(retained.runId)
  const start = screen.getByRole<HTMLButtonElement>("button", {
    name: "Start task",
  })
  expect(start.disabled).toBe(false)
  await view.rerender({ operationPending: true, operationKey: "rebuild" })
  expect(start.disabled).toBe(true)
  await view.rerender({ operationPending: false })
  const picker = await screen.findByRole<HTMLSelectElement>("combobox", {
    name: "Retained setup run",
  })
  expect(picker.value).toBe("")
  expect(screen.getByRole<HTMLInputElement>("checkbox").checked).toBe(true)
  await fireEvent.submit(
    screen.getByRole("form", { name: "New background task" }),
  )
  expect(agentTaskStart).not.toHaveBeenCalled()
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
    expect(screen.getByRole("button", { name: "file name" })).toBeEnabled()
    expect(screen.getByRole("button", { name: "Send" })).toBeEnabled()
  })
  await fireEvent.click(screen.getByRole("button", { name: "file name" }))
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
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
  expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
  await fireEvent.click(screen.getByRole("button", { name: "Refresh" }))
  expect(agentTaskRefresh).toHaveBeenCalled()
  expect(agentTaskDiscard).not.toHaveBeenCalled()
  agentTasks.set({ tasks: [review] })
  await vi.waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Review changes" }),
    ).toBeEnabled(),
  )
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
})

it("requires a complete review and consumes its id when keeping", async () => {
  vi.mocked(agentTaskReview).mockResolvedValue({
    state: review,
    id: "snapshot",
    diff: "+new",
  })
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  const reviewed = await screen.findByRole("region", {
    name: "Review review · Turn 1",
  })
  await fireEvent.click(
    within(reviewed).getByRole("button", { name: "Keep changes" }),
  )
  expect(agentTaskKeep).toHaveBeenCalledWith("api", "review", "snapshot")
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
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
  expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  await fireEvent.click(await screen.findByRole("button", { name: "Discard" }))
  await fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Discard" }),
  )
  await vi.waitFor(() =>
    expect(agentTaskDiscard).toHaveBeenCalledWith("api", "review", "snapshot"),
  )
  expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
  await fireEvent.click(screen.getByRole("button", { name: "Review changes" }))
  expect(await screen.findByRole("button", { name: "Discard" })).toBeEnabled()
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
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
  expect(agentTaskKeep).not.toHaveBeenCalled()
  expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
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
  await screen.findByRole("button", { name: "Review changes" })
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

it("opens a follow-up only on request and forgets it when the turn changes", async () => {
  agentTasks.set({ tasks: [review] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  expect(screen.queryByRole("textbox")).toBeNull()
  await fireEvent.click(screen.getByRole("button", { name: "Ask for changes" }))
  const draft = screen.getByRole("textbox", { name: "Changes for review" })
  expect(draft).toHaveFocus()
  await fireEvent.input(draft, { target: { value: "Old draft" } })
  agentTasks.set({ tasks: [{ ...review, turn: 2 }] })
  await vi.waitFor(() => expect(screen.queryByRole("textbox")).toBeNull())
  await fireEvent.click(screen.getByRole("button", { name: "Ask for changes" }))
  const currentDraft = screen.getByRole("textbox", {
    name: "Changes for review",
  })
  expect(currentDraft).toHaveValue("")
  await fireEvent.input(currentDraft, {
    target: { value: "Use a shorter greeting" },
  })
  await fireEvent.click(screen.getByRole("button", { name: "Send request" }))
  expect(agentTaskAnswer).toHaveBeenCalledExactlyOnceWith(
    "api",
    "review",
    "Use a shorter greeting",
    undefined,
  )
})

it("shows a failure and offers retry again after stopping a running task", async () => {
  const failed = {
    ...review,
    files: 0,
    status: "failed" as const,
    error: "Tests did not pass",
  }
  agentTasks.set({ tasks: [failed] })
  render(BackgroundAgents, { workspaceId: "api", running: true, agents: [] })
  expect(screen.getByText("Tests did not pass")).toBeVisible()
  await fireEvent.click(screen.getByRole("button", { name: "Run again" }))
  expect(agentTaskResume).toHaveBeenCalledExactlyOnceWith("api", "review")
  const running = { ...review, turn: 2, status: "running" as const }
  agentTasks.set({ tasks: [running] })
  await fireEvent.click(await screen.findByRole("button", { name: "Stop" }))
  expect(agentTaskStop).toHaveBeenCalledExactlyOnceWith("api", "review")
  agentTasks.set({ tasks: [{ ...running, status: "stopped" }] })
  expect(await screen.findByRole("button", { name: "Run again" })).toBeEnabled()
  expect(screen.queryByRole("button", { name: "Keep changes" })).toBeNull()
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
