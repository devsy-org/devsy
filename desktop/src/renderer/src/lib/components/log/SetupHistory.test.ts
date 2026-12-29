import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"
import { workspaceLogRuns } from "$lib/ipc/commands.js"
import type { LogIndexResponse, LogRunSummary } from "$shared/workspace-logs.js"
import SetupHistory from "./SetupHistory.svelte"

vi.mock("$lib/ipc/commands.js", () => ({
  workspaceLogRuns: vi.fn(),
  logsOpen: vi.fn(),
  stateReload: vi.fn(),
}))

const recent: LogRunSummary = {
  runId: "11111111-1111-4111-8111-111111111111",
  workspaceIdAtStart: "api",
  workspaceUid: null,
  command: "up",
  createdAt: "2026-12-25T12:00:00Z",
  context: "staging",
  commandState: "succeeded",
  captureState: "partial",
}
const older: LogRunSummary = {
  ...recent,
  runId: "22222222-2222-4222-8222-222222222222",
  workspaceIdAtStart: "old-job",
  commandState: "failed",
  captureState: "complete",
}

function page(runs: LogRunSummary[], nextCursor?: string): LogIndexResponse {
  return { schemaVersion: 1, runs, hasMore: !!nextCursor, nextCursor }
}

function mount() {
  render(SetupHistory, { props: { context: "staging" } })
}

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

describe("Setup history", () => {
  it("keeps filters across a paging error and retries the same page", async () => {
    vi.mocked(workspaceLogRuns)
      .mockResolvedValueOnce(page([recent], "more"))
      .mockRejectedValueOnce(new Error("read failed"))
      .mockResolvedValueOnce(page([recent, older]))
    mount()
    await screen.findByText("Capture partial")
    await fireEvent.click(
      screen.getByRole("button", { name: "Failed commands" }),
    )
    expect(screen.queryByText("api")).toBeNull()
    await fireEvent.input(screen.getByRole("searchbox"), {
      target: { value: " OLD-JOB " },
    })
    await fireEvent.click(screen.getByText("Load older runs"))
    await screen.findByText("read failed")
    await fireEvent.click(screen.getByText("Try again"))
    await screen.findByText("old-job")
    expect(screen.queryByText("api")).toBeNull()
    expect(screen.queryByText("Load older runs")).toBeNull()
    expect(workspaceLogRuns).toHaveBeenLastCalledWith(
      expect.objectContaining({ context: "staging", after: "more" }),
    )
    await fireEvent.input(screen.getByRole("searchbox"), {
      target: { value: "" },
    })
    await fireEvent.click(
      screen.getByRole("button", { name: "Failed commands" }),
    )
    expect(screen.getAllByText("api")).toHaveLength(1)
  })

  it("distinguishes unavailable history from a context without runs", async () => {
    vi.mocked(workspaceLogRuns)
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(page([]))
    mount()
    await screen.findByText("offline")
    expect(screen.queryByText(/No retained/)).toBeNull()
    await fireEvent.click(screen.getByText("Try again"))
    await waitFor(() => expect(screen.getByText(/No retained/)).toBeTruthy())
    expect(screen.queryByText("offline")).toBeNull()
  })

  it("finds an unnamed run by ID without using a workspace selector", async () => {
    vi.mocked(workspaceLogRuns).mockResolvedValue(
      page([recent, { ...older, workspaceIdAtStart: undefined }]),
    )
    mount()
    const search = await screen.findByRole("searchbox")
    await fireEvent.input(search, { target: { value: older.runId } })
    expect(screen.getByText("Unnamed workspace")).toBeTruthy()
    expect(screen.queryByText("api")).toBeNull()
  })
})
