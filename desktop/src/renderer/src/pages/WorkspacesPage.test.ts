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
  defaultWorkspaceView,
  workspaceView,
} from "$lib/stores/workspace-view.js"
import { workspaces, workspacesLoading } from "$lib/stores/workspaces.js"
import type { LogIndexResponse } from "$shared/workspace-logs.js"
import WorkspacesPage from "./WorkspacesPage.svelte"

function show() {
  workspaces.set([
    { id: "api", status: "Running" },
    { id: "web", status: "Stopped", source: { gitBranch: "feature/login" } },
  ])
  workspacesLoading.set(false)
  comparisonsReady.set(true)
  return render(WorkspacesPage)
}

const search = () => screen.getByPlaceholderText(/^Search by name/)

afterEach(() => {
  cleanup()
  workspaces.set([])
  workspaceView.set(defaultWorkspaceView)
})

describe("WorkspacesPage filters", () => {
  it("shows only running workspaces on request", async () => {
    show()
    await fireEvent.click(screen.getByRole("button", { name: "Running (1)" }))

    expect(screen.getByText("api")).toBeTruthy()
    expect(screen.queryByText("web")).toBeNull()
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
