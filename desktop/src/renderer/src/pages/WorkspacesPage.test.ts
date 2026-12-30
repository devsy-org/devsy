import { cleanup, fireEvent, render, screen } from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/ipc/commands.js", () => ({
  compareList: vi.fn(async () => []),
  workspaceLogLatestHooks: vi.fn(async () => null),
  workspaceLogRuns: vi.fn(),
  wslDistributions: vi.fn(async () => []),
  getHostPlatform: vi.fn(async () => null),
  imagePlatforms: vi.fn(async () => []),
}))

import { workspaceLogRuns } from "$lib/ipc/commands.js"
import { comparisonsReady } from "$lib/stores/comparisons.js"
import { activeContext, contextsLoading } from "$lib/stores/contexts.js"
import {
  recordHookFailure,
  resetWorkspaceHealth,
} from "$lib/stores/workspace-health.js"
import {
  defaultWorkspaceView,
  workspaceView,
} from "$lib/stores/workspace-view.js"
import {
  workspaces,
  workspacesLoadError,
  workspacesLoading,
} from "$lib/stores/workspaces.js"
import type { LogIndexResponse } from "$shared/workspace-logs.js"
import WorkspacesPage from "./WorkspacesPage.svelte"

function show() {
  workspaces.set([
    { id: "api", status: "Running", provider: { name: "docker" } },
    {
      id: "web",
      status: "Stopped",
      provider: { name: "kubernetes" },
      statusError: "Unavailable",
      source: { gitBranch: "feature/login" },
    },
  ])
  workspacesLoading.set(false)
  comparisonsReady.set(true)
  return render(WorkspacesPage)
}

const search = () => screen.getByPlaceholderText(/^Search by name/)

afterEach(() => {
  cleanup()
  resetWorkspaceHealth()
  workspaces.set([])
  workspacesLoadError.set("")
  workspaceView.set(defaultWorkspaceView)
})

describe("WorkspacesPage filters", () => {
  it("keeps normal actions available alongside failed setup output", async () => {
    show()
    recordHookFailure(
      { id: "api" },
      {
        runId: "11111111-1111-4111-8111-111111111111",
        invocationId: "a1111111-0000-4000-8000-000000000001",
        hook: "postCreateCommand",
      },
    )
    expect(
      await screen.findByRole("button", { name: "View setup output for api" }),
    ).toBeTruthy()
    expect(
      screen.getByRole("button", { name: "Open terminal in api" }),
    ).toBeTruthy()
  })
  it("shows only running workspaces on request", async () => {
    show()
    await fireEvent.click(screen.getByRole("button", { name: "1 Running" }))

    expect(screen.getByText("api")).toBeTruthy()
    expect(screen.queryByText("web")).toBeNull()
  })

  it("combines provider, status and search filters and resets on context change", async () => {
    activeContext.set("local")
    show()
    await fireEvent.change(screen.getByLabelText("Filter by provider"), {
      target: { value: "kubernetes" },
    })
    expect(screen.getByRole("button", { name: "1 Stopped" })).toBeTruthy()
    expect(
      screen.getByRole("button", { name: "1 Needs attention" }),
    ).toBeTruthy()
    await fireEvent.click(
      screen.getByRole("button", { name: "1 Needs attention" }),
    )
    await fireEvent.input(search(), { target: { value: "login" } })
    expect(screen.getByText("web")).toBeTruthy()
    expect(screen.queryByText("api")).toBeNull()
    activeContext.set("staging")
    await vi.waitFor(() =>
      expect((search() as HTMLInputElement).value).toBe(""),
    )
    expect(
      (screen.getByLabelText("Filter by provider") as HTMLSelectElement).value,
    ).toBe("")
    expect(screen.getByText("api")).toBeTruthy()
    expect(screen.getByText("web")).toBeTruthy()
  })

  it("does not show healthy counts when the list fails to load", () => {
    workspaces.set([])
    workspacesLoading.set(false)
    comparisonsReady.set(true)
    workspacesLoadError.set("Connection failed")
    render(WorkspacesPage)
    expect(screen.getByText("Could not load workspaces")).toBeTruthy()
    expect(screen.queryByLabelText("Workspace overview")).toBeNull()
  })

  it("marks cached counts as stale after a refresh error", () => {
    workspacesLoadError.set("Connection failed")
    show()
    expect(screen.getByText(/Data may be out of date/)).toBeTruthy()
    expect(screen.getByText(/Could not refresh workspaces/)).toBeTruthy()
  })

  it("finds a workspace by branch and keeps the search when reopened", async () => {
    const page = show()
    await fireEvent.input(search(), { target: { value: "login" } })
    expect(screen.queryByText("api")).toBeNull()
    expect(screen.getByText("web")).toBeTruthy()

    page.unmount()
    render(WorkspacesPage)

    expect((search() as HTMLInputElement).value).toBe("login")
    expect(screen.queryByText("api")).toBeNull()
    expect(screen.getByText("web")).toBeTruthy()
  })
})

it("drops the old history when a context changes during a request", async () => {
  const before = window.location.hash
  const pending = Promise.withResolvers<LogIndexResponse>()
  const read = vi.mocked(workspaceLogRuns)
  read.mockReturnValueOnce(pending.promise).mockResolvedValueOnce({
    schemaVersion: 1,
    runs: [],
    hasMore: false,
  })
  try {
    window.location.hash = "#/workspaces?history=true"
    activeContext.set("local")
    contextsLoading.set(false)
    show()
    await vi.waitFor(() =>
      expect(read).toHaveBeenCalledWith(
        expect.objectContaining({ context: "local" }),
      ),
    )
    activeContext.set("staging")
    await screen.findByText(/No retained setup runs/)
    pending.resolve({
      schemaVersion: 1,
      hasMore: false,
      runs: [
        {
          runId: "11111111-1111-4111-8111-111111111111",
          context: "local",
          workspaceUid: null,
          workspaceIdAtStart: "old-project",
          command: "up",
          createdAt: "2026-12-25T10:11:12Z",
          commandState: "failed",
          captureState: "complete",
        },
      ],
    })
    await pending.promise
    expect(screen.getByText("staging")).toBeTruthy()
    expect(screen.queryByText("old-project")).toBeNull()
  } finally {
    cleanup()
    window.location.hash = before
    activeContext.set("")
    contextsLoading.set(true)
    read.mockReset()
  }
})

describe("WorkspacesPage long lists", () => {
  it("renders a page at a time and still searches everything", async () => {
    workspaces.set(Array.from({ length: 60 }, (_, i) => ({ id: `ws-${i}` })))
    workspacesLoading.set(false)
    comparisonsReady.set(true)
    render(WorkspacesPage)

    expect(screen.queryByText("ws-55")).toBeNull()
    await fireEvent.click(
      screen.getByRole("button", { name: "Show more workspaces (10)" }),
    )
    expect(screen.getByText("ws-55")).toBeTruthy()

    await fireEvent.input(search(), { target: { value: "ws-59" } })
    expect(screen.getByText("ws-59")).toBeTruthy()
  })

  it("goes back to the first page when the search changes", async () => {
    workspaces.set(Array.from({ length: 160 }, (_, i) => ({ id: `ws-${i}` })))
    workspacesLoading.set(false)
    comparisonsReady.set(true)
    render(WorkspacesPage)

    await fireEvent.click(
      screen.getByRole("button", { name: "Show more workspaces (110)" }),
    )
    await fireEvent.input(search(), { target: { value: "ws-" } })

    expect(
      screen.getByRole("button", { name: "Show more workspaces (110)" }),
    ).toBeTruthy()
  })
})
