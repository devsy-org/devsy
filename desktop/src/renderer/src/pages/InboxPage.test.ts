import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/svelte"
import { tick } from "svelte"
import { get } from "svelte/store"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/router.js", () => ({ goto: vi.fn() }))
vi.mock("$lib/ipc/events.js", async (original) => ({
  ...(await original<Record<string, unknown>>()),
  onAgentTasksChanged: vi.fn(async () => () => {}),
}))
vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskAnswer: vi.fn(async () => {}),
  agentTaskReview: vi.fn(async (_workspace: string, name: string) => ({
    state: { name, started: "2026-01-01T00:00:00Z", turn: 1, status: "done" },
    id: "snapshot",
    diff: "diff --git a/file b/file\n+new",
  })),
  agentTaskDiscard: vi.fn(async () => {}),
  agentTaskKeep: vi.fn(async () => {}),
  agentTaskList: vi.fn(async () => ({
    tasks: [],
    context: "default",
    refreshFailed: false,
  })),
  agentTaskOutput: vi.fn(async () => "output"),
  agentTaskRefresh: vi.fn(async () => {}),
  agentTaskStop: vi.fn(async () => {}),
  workspaceStop: vi.fn(),
  workspaceExtend: vi.fn(async () => {}),
  workspaceSnapshot: vi.fn(),
  compareList: vi.fn(async () => []),
  workspaceLogLatestHooks: vi.fn(async () => null),
}))

import {
  agentTaskAnswer,
  agentTaskDiscard,
  agentTaskKeep,
  agentTaskList,
  agentTaskRefresh,
  agentTaskReview,
  agentTaskStop,
  compareList,
  type WorkspaceSnapshot,
  workspaceExtend,
  workspaceSnapshot,
} from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import { comparisons } from "$lib/stores/comparisons.js"
import { activeContext } from "$lib/stores/contexts.js"
import { machinesLoading } from "$lib/stores/machines.js"
import {
  providers,
  providersLoadError,
  providersLoading,
} from "$lib/stores/providers.js"
import {
  workspaceJobs,
  workspaces,
  workspacesLoading,
} from "$lib/stores/workspaces.js"
import type { AgentTask, AgentTaskReview } from "$shared/agent-tasks.js"
import InboxPage from "./InboxPage.svelte"

async function extendOnce(button: HTMLButtonElement) {
  const reload = Promise.withResolvers<WorkspaceSnapshot>()
  vi.mocked(workspaceSnapshot).mockReturnValueOnce(reload.promise)
  await fireEvent.click(button)
  expect(button.disabled).toBe(true)
  reload.resolve({ revision: 0, workspaces: get(workspaces), jobs: {} })
  await vi.waitFor(() => expect(button.disabled).toBe(false))
  expect(workspaceExtend).toHaveBeenCalledExactlyOnceWith("api", 168)
}

function show(list: Parameters<typeof providers.set>[0]) {
  providers.set(list)
  providersLoading.set(false)
  workspacesLoading.set(false)
  machinesLoading.set(false)
  render(InboxPage)
}

afterEach(() => {
  cleanup()
  workspaces.set([])
  workspaceJobs.set({})
  comparisons.set([])
  agentTasks.set({ tasks: [] })
  vi.mocked(compareList).mockResolvedValue([])
  providersLoadError.set(undefined)
  vi.clearAllMocks()
})

describe("InboxPage first run", () => {
  it("asks for a provider when there are none", () => {
    show([])
    expect(screen.getByText("Add a provider to get started")).toBeTruthy()
    expect(screen.queryByRole("button", { name: "New workspace" })).toBeNull()
  })

  it("asks to finish setup when no provider is initialized", () => {
    show([{ name: "docker", state: { initialized: false } }])
    expect(screen.getByText("Finish setting up a provider")).toBeTruthy()
    expect(screen.getByRole("button", { name: "Open providers" })).toBeTruthy()
  })

  it("offers a new workspace once a provider is ready", () => {
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.getByRole("button", { name: "New workspace" })).toBeTruthy()
  })

  it("shows a load failure instead of asking for a first provider", () => {
    providersLoadError.set("cli is broken")
    show([])
    expect(screen.getByText("Could not load providers")).toBeTruthy()
    expect(screen.queryByText("Add a provider to get started")).toBeNull()
  })
})

describe("InboxPage items", () => {
  it("keeps older questions visible and enables replies once the other task stops", async () => {
    workspaces.set([{ id: "api", status: "Running" }] as Parameters<
      typeof workspaces.set
    >[0])
    const first: AgentTask = {
      workspace: "api",
      name: "first",
      task: "Add an endpoint",
      status: "waiting",
      turn: 1,
      started: "2026-01-01T00:00:00Z",
      question: "Which endpoint?",
      options: ["Health", "Metrics"],
      files: 0,
      added: 0,
      removed: 0,
    }
    const second: AgentTask = {
      ...first,
      name: "second",
      question: "Which framework?",
      started: "2026-01-02T00:00:00Z",
    }
    const ignored: AgentTask = {
      ...first,
      name: "ignored",
      question: "Ignore me?",
      discarded: true,
    }
    const newer: AgentTask = {
      ...first,
      name: "newer",
      task: "Update dependencies",
      status: "running",
      started: "2026-01-03T00:00:00Z",
    }
    agentTasks.set({ tasks: [first, second, ignored, newer] })
    show([{ name: "docker", state: { initialized: true } }])

    expect(await screen.findByText("Which endpoint?")).toBeTruthy()
    const waiting = within(
      screen.getByRole("region", { name: "Waiting on you" }),
    )
    expect(waiting.getByText("Which framework?")).toBeTruthy()
    expect(waiting.queryByText("Ignore me?")).toBeNull()
    for (const button of waiting.getAllByRole<HTMLButtonElement>("button", {
      name: /^(Health|Send)$/,
    }))
      expect(button.disabled).toBe(true)

    agentTasks.set({
      tasks: [first, second, ignored, { ...newer, status: "done" }],
    })

    await vi.waitFor(() => {
      expect(waiting.getByText("Which endpoint?")).toBeTruthy()
      expect(waiting.getByText("Which framework?")).toBeTruthy()
      for (const button of waiting.getAllByRole<HTMLButtonElement>("button", {
        name: /^(Health|Send)$/,
      }))
        expect(button.disabled).toBe(false)
    })
  })

  it("lists failed starts, near expiry and comparisons to review", async () => {
    workspaces.set([
      { id: "payments", status: "Failed" },
      {
        id: "api",
        status: "Running",
        expiresAt: new Date(Date.now() + 3_600_000).toISOString(),
        onExpiry: "delete",
      },
      { id: "fine", status: "Running" },
    ] as Parameters<typeof workspaces.set>[0])
    vi.mocked(compareList).mockResolvedValue([
      {
        name: "tax",
        created: "2026-01-01T00:00:00Z",
        options: { task: "t", agents: [], tries: 1, source: "/repo" },
        candidates: [{ id: "a", agent: "a", try: 1, state: "changed" }],
      },
    ])
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.getByText("The last start failed")).toBeTruthy()
    expect(screen.getByText("Due to be deleted within a day")).toBeTruthy()
    expect(
      await screen.findByText(
        "Agents finished. Review the results and keep one",
      ),
    ).toBeTruthy()
    expect(document.querySelectorAll('[data-slot="inbox-item"]')).toHaveLength(
      3,
    )
  })

  it("updates deadlines with the clock without republishing workspaces", async () => {
    vi.useFakeTimers()
    try {
      const now = new Date("2030-01-01T12:00:00Z")
      vi.setSystemTime(now)
      const deadline = new Date(now.getTime() + 7 * 24 * 60 * 60 * 1000)
      workspaces.set([
        {
          id: "api",
          status: "Running",
          expiresAt: deadline.toISOString(),
          onExpiry: "delete",
        },
        {
          id: "imported",
          status: "Running",
          expiresAt: deadline.toISOString(),
          onExpiry: "delete",
          imported: true,
        },
        {
          id: "invalid",
          status: "Running",
          expiresAt: "invalid",
          onExpiry: "delete",
        },
      ])
      show([{ name: "docker", state: { initialized: true } }])
      expect(screen.queryByText("api")).toBeNull()
      await vi.advanceTimersByTimeAsync(30_000)
      await tick()
      expect(screen.getByText("Due to be deleted in 7 days")).toBeTruthy()
      expect(screen.getByText("Due to be stopped in 7 days")).toBeTruthy()
      expect(
        screen.getAllByText(`Deadline: ${deadline.toLocaleString()}`),
      ).toHaveLength(2)
      expect(screen.queryByText("invalid")).toBeNull()
      vi.setSystemTime(deadline.getTime() - 30_000)
      await vi.advanceTimersByTimeAsync(30_000)
      await tick()
      expect(screen.getAllByText("Expired")).toHaveLength(2)
      expect(screen.queryByText(/within a day/)).toBeNull()
      await extendOnce(
        screen.getAllByRole<HTMLButtonElement>("button", {
          name: "Keep a week longer",
        })[0],
      )
    } finally {
      cleanup()
      vi.useRealTimers()
    }
  })

  it("keeps an expiring workspace a week longer without changing what happens then", async () => {
    workspaces.set([
      {
        id: "api",
        status: "Running",
        expiresAt: new Date(Date.now() + 3_600_000).toISOString(),
        onExpiry: "delete",
      },
    ] as Parameters<typeof workspaces.set>[0])
    show([{ name: "docker", state: { initialized: true } }])

    await extendOnce(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Keep a week longer",
      }),
    )
  })

  it("keeps an earlier question when a newer task has started", () => {
    workspaces.set([{ id: "api", status: "Running" }] as Parameters<
      typeof workspaces.set
    >[0])
    const task = { workspace: "api", turn: 1, files: 0, added: 0, removed: 0 }
    agentTasks.set({
      tasks: [
        {
          ...task,
          name: "old",
          task: "Change the format",
          status: "waiting",
          question: "Keep the old format?",
          started: "2026-01-01T00:00:00Z",
        },
        {
          ...task,
          name: "new",
          task: "Add a health check",
          status: "running",
          started: "2026-01-02T00:00:00Z",
        },
      ],
    })
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.getByText("Keep the old format?")).toBeTruthy()
    expect(screen.getByText("Add a health check")).toBeTruthy()
  })

  it("stays out of the way when nothing is wrong", () => {
    workspaces.set([{ id: "fine", status: "Running" }] as Parameters<
      typeof workspaces.set
    >[0])
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.queryByText("Waiting on you")).toBeNull()
  })
})

describe("Inbox freshness", () => {
  const question: AgentTask = {
    workspace: "api",
    name: "question",
    task: "Choose",
    status: "waiting",
    turn: 1,
    started: "2026-01-01T00:00:00Z",
    question: "Which?",
    questionId: "q1",
    options: ["Yes"],
    files: 0,
    added: 0,
    removed: 0,
  }
  const healthy = {
    ...question,
    workspace: "web",
    name: "healthy",
    question: "Healthy?",
  }
  const setup = (tasks: AgentTask[]) => {
    workspaces.set([
      { id: "api", status: "Running" },
      { id: "web", status: "Running" },
    ] as Parameters<typeof workspaces.set>[0])
    agentTasks.set({ tasks })
    show([{ name: "docker", state: { initialized: true } }])
  }
  it("warns on an empty failed refresh and retries to a confirmed empty list", async () => {
    activeContext.set("default")
    agentTasks.set({ context: "default", tasks: [], refreshFailed: true })
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.getByText("Could not refresh agent tasks")).toBeTruthy()
    expect(screen.queryByText("Nothing needs you")).toBeNull()
    await fireEvent.click(screen.getByRole("button", { name: "Retry" }))
    await vi.waitFor(() =>
      expect(screen.getByText("Nothing needs you")).toBeTruthy(),
    )
    expect(agentTaskRefresh).toHaveBeenCalledOnce()
    expect(agentTaskList).toHaveBeenCalledOnce()
  })

  it("hides the previous context's warning and tasks", async () => {
    activeContext.set("new")
    agentTasks.set({ context: "old", tasks: [question], refreshFailed: true })
    workspaces.set([{ id: "api", status: "Running" }] as Parameters<
      typeof workspaces.set
    >[0])
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.queryByText("Could not refresh agent tasks")).toBeNull()
    expect(screen.queryByText("Which?")).toBeNull()
  })

  it("blocks cached questions, retries without enabling them, and clears an obsolete answer", async () => {
    setup([question, healthy])
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Answer for api",
    })
    await fireEvent.input(input, { target: { value: "old answer" } })
    agentTasks.set({ tasks: [{ ...question, stale: true }, healthy] })
    const row = (await screen.findByText("Last known state")).closest("li")
    const other = screen.getByText("Healthy?").closest("li")
    if (!row || !other) throw new Error("Expected both Inbox rows")
    expect(within(row).getByRole<HTMLInputElement>("textbox").disabled).toBe(
      true,
    )
    for (const name of ["Send", "Yes", "Dismiss the question from api"])
      expect(
        within(row).getByRole<HTMLButtonElement>("button", { name }).disabled,
      ).toBe(true)
    expect(
      within(other).getByRole<HTMLButtonElement>("button", { name: "Send" })
        .disabled,
    ).toBe(false)
    await fireEvent.click(within(row).getByRole("button", { name: "Yes" }))
    await fireEvent.click(within(row).getByRole("button", { name: /Dismiss/ }))
    await fireEvent.click(within(row).getByRole("button", { name: "Refresh" }))
    expect(
      within(row).getByRole<HTMLButtonElement>("button", { name: "Send" })
        .disabled,
    ).toBe(true)
    expect(agentTaskRefresh).toHaveBeenCalledOnce()
    expect(agentTaskAnswer).not.toHaveBeenCalled()
    expect(agentTaskStop).not.toHaveBeenCalled()
    agentTasks.set({
      tasks: [
        { ...question, questionId: "q2", question: "New question?" },
        healthy,
      ],
    })
    await vi.waitFor(() =>
      expect(screen.getByText("New question?")).toBeTruthy(),
    )
    expect(
      screen.getByRole<HTMLInputElement>("textbox", { name: "Answer for api" })
        .value,
    ).toBe("")
  })

  it("preserves a draft through unrelated updates but never sends it to a replacement question", async () => {
    setup([question, healthy])
    const input = () =>
      screen.getByRole<HTMLInputElement>("textbox", { name: "Answer for api" })
    await fireEvent.input(input(), { target: { value: "old draft" } })
    agentTasks.set({ tasks: [{ ...question }, { ...healthy, stale: true }] })
    await screen.findByText("Last known state")
    expect(input().value).toBe("old draft")
    agentTasks.set({ tasks: [{ ...question, questionId: "q2" }] })
    await vi.waitFor(() => expect(input().value).toBe(""))
    await fireEvent.click(screen.getByRole("button", { name: "Send" }))
    expect(agentTaskAnswer).not.toHaveBeenCalled()
    await fireEvent.input(input(), { target: { value: "new draft" } })
    await fireEvent.click(screen.getByRole("button", { name: "Send" }))
    expect(agentTaskAnswer).toHaveBeenCalledWith(
      "api",
      "question",
      "new draft",
      "q2",
    )
  })

  it("drops output on a new turn and blocks stopping stale work", async () => {
    const running: AgentTask = { ...question, status: "running" }
    setup([running])
    await fireEvent.click(screen.getByRole("button", { name: "Watch output" }))
    await screen.findByText("output")
    agentTasks.set({ tasks: [{ ...running, turn: 2 }] })
    await screen.findByRole("button", { name: "Watch output" })
    expect(screen.queryByText("output")).toBeNull()
    await fireEvent.click(screen.getByRole("button", { name: "Watch output" }))
    await screen.findByText("output")
    agentTasks.set({ tasks: [{ ...running, turn: 2, stale: true }] })
    await screen.findByText("Last known state")
    expect(screen.queryByText("output")).toBeNull()
    const stop = screen.getByRole<HTMLButtonElement>("button", { name: "Stop" })
    expect(stop.disabled).toBe(true)
    await fireEvent.click(stop)
    expect(agentTaskStop).not.toHaveBeenCalled()
  })

  function reviewButton(name: string) {
    return screen.getByRole<HTMLButtonElement>("button", { name })
  }

  async function clickDecision(name: string) {
    await vi.waitFor(() => expect(reviewButton(name).disabled).toBe(false))
    await fireEvent.click(reviewButton(name))
  }

  it("requires review in Inbox and sends the reviewed id", async () => {
    const done: AgentTask = { ...question, status: "done", files: 1 }
    setup([done])
    expect(screen.queryByRole("button", { name: "Keep" })).toBeNull()
    await fireEvent.click(
      screen.getByRole("button", { name: "Review changes" }),
    )
    await screen.findByText("+new")
    agentTasks.set({ tasks: [{ ...done }, { ...healthy, stale: true }] })
    await screen.findByText("Last known state")
    await clickDecision("Keep")
    expect(agentTaskKeep).toHaveBeenCalledWith("api", "question", "snapshot")
    expect(screen.queryByRole("button", { name: "Keep" })).toBeNull()
  })

  it("does not restore a review that finishes after leaving its filter", async () => {
    const done: AgentTask = { ...question, status: "done", files: 1 }
    const pending = Promise.withResolvers<AgentTaskReview>()
    vi.mocked(agentTaskReview).mockReturnValueOnce(pending.promise)
    setup([done, healthy])
    await fireEvent.click(
      screen.getByRole("button", { name: "Review changes" }),
    )
    await screen.findByText("Loading changes…")
    await fireEvent.click(
      screen.getByRole("button", { name: /^Waiting on you/ }),
    )
    pending.resolve({ state: done, id: "snapshot", diff: "+old review" })
    await fireEvent.click(
      screen.getByRole("button", { name: /^Ready to review/ }),
    )
    await vi.waitFor(() =>
      expect(reviewButton("Review changes").disabled).toBe(false),
    )
    expect(screen.queryByText("+old review")).toBeNull()
    expect(screen.queryByRole("button", { name: "Keep" })).toBeNull()
  })

  it("requires a fresh review after discard fails", async () => {
    const done: AgentTask = { ...question, status: "done", files: 1 }
    vi.mocked(agentTaskDiscard).mockRejectedValueOnce(
      new Error("Review changed"),
    )
    setup([done])
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
    await fireEvent.click(
      screen.getByRole("button", { name: "Review changes" }),
    )
    await clickDecision("Discard")
    await fireEvent.click(
      screen.getByRole("button", { name: "Discard changes" }),
    )
    await vi.waitFor(() =>
      expect(agentTaskDiscard).toHaveBeenCalledWith(
        "api",
        "question",
        "snapshot",
      ),
    )
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
    await fireEvent.click(
      await screen.findByRole("button", { name: "Review again" }),
    )
    await vi.waitFor(() => expect(reviewButton("Discard").disabled).toBe(false))
  })

  it("closes a prior discard confirmation and clears a loaded diff on loss of freshness", async () => {
    const done: AgentTask = { ...question, status: "done", files: 1 }
    setup([done, healthy])
    await fireEvent.click(
      screen.getByRole("button", { name: "Review changes" }),
    )
    await clickDecision("Discard")
    const confirm = await screen.findByRole("button", {
      name: "Discard changes",
    })
    expect(screen.getByText("+new")).toBeTruthy()
    agentTasks.set({ tasks: [{ ...done, stale: true }, healthy] })
    confirm.click()
    await vi.waitFor(() =>
      expect(
        screen.queryByRole("button", { name: "Discard changes" }),
      ).toBeNull(),
    )
    expect(screen.queryByText("+new")).toBeNull()
    expect(screen.queryByRole("button", { name: "Keep" })).toBeNull()
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull()
    expect(reviewButton("Review changes").disabled).toBe(true)
    expect(agentTaskKeep).not.toHaveBeenCalled()
    expect(agentTaskDiscard).not.toHaveBeenCalled()
    agentTasks.set({ tasks: [done, healthy] })
    await vi.waitFor(() =>
      expect(reviewButton("Review changes").disabled).toBe(false),
    )
    expect(screen.queryByRole("button", { name: "Keep" })).toBeNull()
  })
})

describe("InboxPage filters", () => {
  const task = (name: string, fields: Partial<AgentTask>): AgentTask => ({
    workspace: name,
    name,
    task: `${name} task`,
    status: "waiting",
    turn: 1,
    started: "2026-01-01T00:00:00Z",
    files: 0,
    added: 0,
    removed: 0,
    ...fields,
  })
  const asking = task("api", { question: "Which endpoint?" })
  const failed = task("web", { status: "failed", error: "Tests broke" })
  const search = () =>
    screen.getByRole<HTMLInputElement>("searchbox", {
      name: "Search the Inbox",
    })
  const type = (value: string) =>
    fireEvent.input(search(), { target: { value } })
  const region = (name: string) => screen.queryByRole("region", { name })

  function showTasks() {
    workspaces.set([
      { id: "api", status: "Running" },
      { id: "web", status: "Running" },
    ] as Parameters<typeof workspaces.set>[0])
    agentTasks.set({ tasks: [asking, failed] })
    show([{ name: "docker", state: { initialized: true } }])
  }

  afterEach(() => activeContext.set("default"))

  it("narrows by text and group, keeping totals and typed answers", async () => {
    showTasks()
    const answer = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Answer for api",
    })
    await fireEvent.input(answer, { target: { value: "health" } })

    await type("  TESTS BROKE ")
    expect(screen.queryByRole("textbox", { name: "Answer for api" })).toBeNull()
    expect(screen.getByText("1 of 2")).toBeTruthy()
    expect(
      screen.getByRole("button", { name: "Waiting on you 1" }),
    ).toBeTruthy()

    await type("")
    expect(answer.value).toBe("health")

    await fireEvent.click(screen.getByRole("button", { name: /^Working/ }))
    expect(region("Waiting on you")).toBeNull()
    expect(screen.getByText("No matching items")).toBeTruthy()
  })

  it("filters providers without assigning mixed or incomplete comparisons and keeps drafts", async () => {
    workspaces.set([
      { id: "api", provider: { name: "docker" } },
      { id: "web", provider: { name: "kubernetes" } },
      { id: "unknown" },
    ])
    agentTasks.set({
      tasks: [asking, failed, task("unknown", { question: "Unknown?" })],
    })
    vi.mocked(compareList).mockResolvedValue([
      {
        name: "mixed",
        created: "",
        options: { task: "compare", agents: [], tries: 1, source: "/repo" },
        candidates: [
          { id: "a", agent: "a", try: 1, state: "changed", provider: "docker" },
          {
            id: "b",
            agent: "b",
            try: 1,
            state: "changed",
            provider: "kubernetes",
          },
        ],
      },
      {
        name: "incomplete",
        created: "",
        options: { task: "compare", agents: [], tries: 1, source: "/repo" },
        candidates: [
          { id: "a", agent: "a", try: 1, state: "changed", provider: "docker" },
          { id: "b", agent: "b", try: 1, state: "changed" },
        ],
      },
    ])
    show([{ name: "docker", state: { initialized: true } }])
    await screen.findByText("mixed")
    const answer = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Answer for api",
    })
    await fireEvent.input(answer, { target: { value: "draft" } })
    const select = screen.getByRole("combobox", { name: "Filter by provider" })
    await fireEvent.change(select, { target: { value: "provider:docker" } })
    expect(screen.queryByRole("link", { name: "mixed" })).toBeNull()
    expect(screen.queryByRole("link", { name: "incomplete" })).toBeNull()
    expect(screen.getByText("Tests broke").closest("li")?.hidden).toBe(true)
    await fireEvent.change(select, { target: { value: "unknown" } })
    expect(screen.getByText("mixed")).toBeTruthy()
    expect(screen.getByText("incomplete")).toBeTruthy()
    expect(screen.getByText("Unknown?")).toBeTruthy()
    await fireEvent.change(select, { target: { value: "all" } })
    expect(answer.value).toBe("draft")
  })

  it("clears an empty match and returns focus to the search", async () => {
    showTasks()
    await type("nothing like this")
    expect(screen.queryByText("Nothing needs you")).toBeNull()

    await fireEvent.click(screen.getByRole("button", { name: "Clear filters" }))
    expect(search().value).toBe("")
    expect(document.activeElement).toBe(search())
    expect(region("Waiting on you")).toBeTruthy()
  })

  it("applies the filters to items that change while open", async () => {
    showTasks()
    await fireEvent.click(
      screen.getByRole("button", { name: /^Ready to review/ }),
    )
    expect(screen.getByText("No matching items")).toBeTruthy()

    agentTasks.set({
      tasks: [asking, { ...failed, status: "done", files: 1 }],
    })
    await vi.waitFor(() => expect(region("Ready to review")).toBeTruthy())
    expect(screen.queryByText("No matching items")).toBeNull()

    agentTasks.set({ tasks: [] })
    await vi.waitFor(() =>
      expect(screen.getByText("Nothing needs you")).toBeTruthy(),
    )
    expect(screen.queryByText("No matching items")).toBeNull()
  })

  it("starts unfiltered after the context changes", async () => {
    showTasks()
    await type("endpoint")
    await fireEvent.click(screen.getByRole("button", { name: /^Working/ }))

    activeContext.set("staging")
    await vi.waitFor(() => expect(search().value).toBe(""))
    expect(
      screen.getByRole("button", { name: /^All /, pressed: true }),
    ).toBeTruthy()
  })
})

describe("InboxPage failed operations", () => {
  it("lists a workspace that could not be created, with the reason", () => {
    workspaces.set([{ id: "api" }])
    workspaceJobs.set({
      api: {
        commandId: "c1",
        activity: "creating",
        state: "failed",
        phase: "Refreshing status",
        error: "The image build failed.",
      },
    })
    show([{ name: "docker", state: { initialized: true } }])
    expect(
      screen.getByText("Create failed: The image build failed."),
    ).toBeTruthy()
  })
})

describe("InboxPage running operations", () => {
  it("lists a workspace that is being created with its current step", () => {
    workspaces.set([{ id: "api" }])
    workspaceJobs.set({
      api: {
        commandId: "c1",
        activity: "creating",
        state: "running",
        phase: "[3/9] RUN apt-get install -y build-essential",
      },
    })
    show([{ name: "docker", state: { initialized: true } }])
    expect(
      screen.getByText(
        "Creating: [3/9] RUN apt-get install -y build-essential",
      ),
    ).toBeTruthy()
  })

  it("lists a stalled status refresh as a problem, not as work", () => {
    workspaces.set([{ id: "api" }])
    workspaceJobs.set({
      api: {
        commandId: "c1",
        activity: "starting",
        state: "reconciling",
        phase: "Refreshing status",
        refreshError: "cli unavailable",
      },
    })
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.queryByText("Starting: Refreshing status")).toBeNull()
    expect(screen.queryByText("Nothing needs you")).toBeNull()
    expect(screen.getByText("Status may be out of date")).toBeTruthy()
  })
})
