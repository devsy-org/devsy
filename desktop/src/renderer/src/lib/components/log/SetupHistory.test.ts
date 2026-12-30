import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"
import { workspaceLogRunCancel, workspaceLogRuns } from "$lib/ipc/commands.js"
import type { LogIndexResponse, LogRunSummary } from "$shared/workspace-logs.js"
import SetupHistory from "./SetupHistory.svelte"

vi.mock("$lib/ipc/commands.js", () => ({
  workspaceLogRuns: vi.fn(),
  workspaceLogRunRead: vi.fn().mockResolvedValue(undefined),
  workspaceLogRunCancel: vi.fn(),
  workspaceLogRunExport: vi.fn(),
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

  it("intersects capture, command and search filters across pages and navigation", async () => {
    vi.mocked(workspaceLogRunCancel).mockResolvedValue(undefined)
    const unavailable = {
      ...older,
      runId: "33333333-3333-4333-8333-333333333333",
      workspaceIdAtStart: "old-unavailable",
      captureState: "unavailable" as const,
    }
    const recording = {
      ...older,
      runId: "44444444-4444-4444-8444-444444444444",
      workspaceIdAtStart: "old-recording",
      captureState: "recording" as const,
    }
    const partial = {
      ...recent,
      runId: "55555555-5555-4555-8555-555555555555",
      workspaceIdAtStart: "old-partial",
      commandState: "failed" as const,
    }
    vi.mocked(workspaceLogRuns)
      .mockResolvedValueOnce(page([recent, older, recording], "more"))
      .mockResolvedValueOnce(page([unavailable, partial]))
    mount()
    const search = await screen.findByRole("searchbox")
    await fireEvent.input(search, { target: { value: " OLD " } })
    const incomplete = screen.getByRole("button", { name: "Incomplete output" })
    const failed = screen.getByRole("button", { name: "Failed commands" })
    await fireEvent.click(incomplete)
    await fireEvent.click(failed)
    expect(
      screen.getByText(/No loaded runs match.*Load older runs/),
    ).toBeTruthy()
    await fireEvent.click(
      screen.getByRole("button", { name: "Load older runs" }),
    )
    const row = await screen.findByRole("button", { name: /old-partial/ })
    expect(screen.getByRole("button", { name: /old-unavailable/ })).toBeTruthy()
    expect(screen.queryByText("old-recording")).toBeNull()
    expect(screen.queryByText("old-job")).toBeNull()
    expect(screen.queryByText("api")).toBeNull()
    await fireEvent.click(row)
    const back = screen.getByRole("button", { name: "Back to runs" })
    await waitFor(() => expect(document.activeElement).toBe(back))
    await fireEvent.click(back)
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: /old-partial/ }),
      ),
    )
    expect((screen.getByRole("searchbox") as HTMLInputElement).value).toBe(
      " OLD ",
    )
    expect(
      screen
        .getByRole("button", { name: "Incomplete output" })
        .getAttribute("aria-pressed"),
    ).toBe("true")
    expect(
      screen
        .getByRole("button", { name: "Failed commands" })
        .getAttribute("aria-pressed"),
    ).toBe("true")
  })

  it("offers older runs when the first page is empty", async () => {
    vi.mocked(workspaceLogRuns)
      .mockResolvedValueOnce(page([], "more"))
      .mockResolvedValueOnce(page([older]))
    mount()
    expect(
      await screen.findByText(/No runs loaded.*Load older runs/),
    ).toBeTruthy()
    await fireEvent.click(
      screen.getByRole("button", { name: "Load older runs" }),
    )
    expect(await screen.findByText("old-job")).toBeTruthy()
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
