import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/router.js", () => ({ goto: vi.fn() }))
vi.mock("$lib/ipc/commands.js", () => ({
  workspaceStop: vi.fn(),
  workspaceExtend: vi.fn(async () => {}),
  compareList: vi.fn(async () => []),
  workspaceLogLatestHooks: vi.fn(async () => null),
}))

import { compareList, workspaceExtend } from "$lib/ipc/commands.js"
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
import type { AgentTask } from "$shared/agent-tasks.js"
import InboxPage from "./InboxPage.svelte"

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
    expect(screen.getByText("Will be deleted within a day")).toBeTruthy()
    expect(
      await screen.findByText(
        "Agents finished. Review the results and keep one",
      ),
    ).toBeTruthy()
    expect(document.querySelectorAll('[data-slot="inbox-item"]')).toHaveLength(
      3,
    )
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

    screen.getByRole("button", { name: "Keep a week longer" }).click()

    await vi.waitFor(() => {
      expect(workspaceExtend).toHaveBeenCalledWith("api", 168)
    })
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
      screen.getByRole("button", { name: "Waiting on you 2" }),
    ).toBeTruthy()

    await type("")
    expect(answer.value).toBe("health")

    await fireEvent.click(screen.getByRole("button", { name: /^Working/ }))
    expect(region("Waiting on you")).toBeNull()
    expect(screen.getByText("No matching items")).toBeTruthy()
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
      screen.getByRole("button", { name: "All", pressed: true }),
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
