import { cleanup, fireEvent, render, waitFor } from "@testing-library/svelte"
import type { ComponentProps } from "svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { mockInvoke, resetTauriMocks } from "$lib/__mocks__/tauri.js"
import {
  MOCK_INV_POST_CREATE_FAILED,
  MOCK_INV_POST_CREATE_OK,
  MOCK_INV_SILENT_OK,
  MOCK_INV_UNCAPTURED,
  MOCK_RUN_FAILED,
  MOCK_RUN_OK,
  MOCK_RUN_PARTIAL,
  MOCK_RUN_REMOVED,
  mockLogRunRead,
  mockLogRuns,
} from "$lib/ipc/mock.js"
import { toasts } from "$lib/stores/toasts.js"
import type { LogReadResponse } from "$shared/workspace-logs.js"
import WorkspaceRunLogs from "./WorkspaceRunLogs.svelte"

vi.mock("$lib/stores/toasts.js", () => ({
  toasts: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

afterEach(cleanup)
beforeEach(() => {
  resetTauriMocks()
  vi.clearAllMocks()
  mockInvoke.mockImplementation(
    async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === "workspace_log_runs") return mockLogRuns(args ?? {})
      if (cmd === "workspace_log_run_read") return mockLogRunRead(args ?? {})
      if (cmd === "workspace_log_run_cancel") return undefined
      if (cmd === "workspace_log_run_export") return { status: "canceled" }
      throw new Error(`unexpected ${cmd}`)
    },
  )
})

const base = {
  context: "default",
  workspaceId: "my-project",
  workspaceUid: "ws-001",
}

// "context" is also a Svelte mount option, so props must be nested.
const mount = (props: ComponentProps<typeof WorkspaceRunLogs>) =>
  render(WorkspaceRunLogs, { props })

function reads() {
  return mockInvoke.mock.calls.filter((c) => c[0] === "workspace_log_run_read")
}

describe("WorkspaceRunLogs", () => {
  it("defaults to the latest run and lists its steps with outcomes", async () => {
    const ui = mount(base)
    await waitFor(() => expect(ui.getByText("Failed")).toBeTruthy())
    expect(reads()[0][1]).toMatchObject({
      runId: MOCK_RUN_FAILED,
      context: "default",
    })
    expect(ui.getByText("Skipped")).toBeTruthy()
    expect(ui.getByText("Already attempted, not run again")).toBeTruthy()
    expect(ui.getByText(/exit code 1/)).toBeTruthy()
  })

  it("updates the run list when the selected run finishes", async () => {
    const answer = mockInvoke.getMockImplementation()
    mockInvoke.mockImplementation(async (cmd, args) => {
      const result = await answer?.(cmd, args)
      if (cmd !== "workspace_log_runs") return result
      const listed = result as ReturnType<typeof mockLogRuns>
      return {
        ...listed,
        runs: listed.runs.map((run) => ({ ...run, commandState: "running" })),
      }
    })
    const ui = mount(base)
    await waitFor(() => expect(ui.getByText("Command failed")).toBeTruthy())
    const selected = ui.container.querySelector("option")
    expect(selected?.textContent).toMatch(/- failed$/)
  })

  it("shows a skipped step reason even with zero output", async () => {
    const ui = mount({
      ...base,
      pinnedRunId: MOCK_RUN_FAILED,
      pinnedInvocationId: "a1111111-0000-4000-8000-000000000002",
    })
    await waitFor(() =>
      expect(
        ui.getAllByText("Already attempted, not run again").length,
      ).toBeGreaterThan(1),
    )
  })

  it("distinguishes silent success from output that was never captured", async () => {
    const ok = mount({
      ...base,
      pinnedRunId: MOCK_RUN_OK,
      pinnedInvocationId: MOCK_INV_SILENT_OK,
    })
    await waitFor(() =>
      expect(
        ok.getByText("Completed with no output (captured, 0 bytes)."),
      ).toBeTruthy(),
    )
    cleanup()
    const partial = mount({
      ...base,
      pinnedRunId: MOCK_RUN_PARTIAL,
      pinnedInvocationId: MOCK_INV_UNCAPTURED,
    })
    await waitFor(() =>
      expect(
        partial.getByText("Output was not captured for this step."),
      ).toBeTruthy(),
    )
  })

  it("renders deferred hooks and successful output as literal text", async () => {
    const ui = mount({
      ...base,
      pinnedRunId: MOCK_RUN_OK,
      pinnedInvocationId: MOCK_INV_POST_CREATE_OK,
    })
    await waitFor(() =>
      expect(ui.getByText("installed 12 packages")).toBeTruthy(),
    )
    expect(ui.getByText("no trailing newline")).toBeTruthy()
    expect(ui.getByText("Deferred")).toBeTruthy()
  })

  it("opens a failing invocation directly and keeps JSON and HTML literal", async () => {
    const ui = mount({
      ...base,
      pinnedRunId: MOCK_RUN_FAILED,
      pinnedInvocationId: MOCK_INV_POST_CREATE_FAILED,
    })
    await waitFor(() =>
      expect(
        ui.getByText('{"level":"error","msg":"not a log line"}'),
      ).toBeTruthy(),
    )
    expect(ui.getByText("<b>literal</b>")).toBeTruthy()
    expect(ui.container.querySelector("b")).toBeNull()
  })

  it("falls back to the run's failed steps when the invocation is unknown", async () => {
    const ui = mount({
      ...base,
      pinnedRunId: MOCK_RUN_FAILED,
      pinnedInvocationId: "a9999999-0000-4000-8000-000000000009",
    })
    await waitFor(() =>
      expect(ui.getByText(/The linked step is not in this run/)).toBeTruthy(),
    )
    await waitFor(() => expect(ui.getByText("npm install")).toBeTruthy())
  })

  it("keeps an explicit older run when a new operation run arrives", async () => {
    const ui = mount(base)
    await waitFor(() => expect(ui.getByText("Failed")).toBeTruthy())
    const select = ui.getByLabelText("Run") as HTMLSelectElement
    await fireEvent.change(select, { target: { value: MOCK_RUN_OK } })
    await waitFor(() => expect(ui.getByText("Deferred")).toBeTruthy())
    await ui.rerender({
      operationRunId: "55555555-5555-4555-8555-555555555555",
    })
    await waitFor(() => expect(select.value).toBe(MOCK_RUN_OK))
  })

  it("renders a read-only branch for a removed workspace with stored identity", async () => {
    const ui = mount({
      context: "default",
      readOnly: true,
      pinnedRunId: MOCK_RUN_REMOVED,
    })
    await waitFor(() => expect(ui.getByText(/Read-only history/)).toBeTruthy())
    expect(ui.getByText(/deleted-project/)).toBeTruthy()
    const [, args] = reads()[0]
    expect(args).toMatchObject({ runId: MOCK_RUN_REMOVED })
    expect(args.workspaceId).toBeUndefined()
    expect(args.workspaceUid).toBeUndefined()
    const listCall = mockInvoke.mock.calls.find(
      (c) => c[0] === "workspace_log_runs",
    )
    expect(listCall?.[1].workspaceId).toBeUndefined()
  })

  it("asks only for readers to cancel when unmounted", async () => {
    const ui = mount(base)
    await waitFor(() => expect(ui.getByText("Failed")).toBeTruthy())
    ui.unmount()
    const channels = mockInvoke.mock.calls.map((c) => c[0])
    expect(channels).toContain("workspace_log_run_cancel")
    expect(channels).not.toContain("workspace_cancel")
  })

  it("exports through the main process and treats cancel as normal", async () => {
    const ui = mount(base)
    await waitFor(() => expect(ui.getByText("Failed")).toBeTruthy())
    await fireEvent.click(ui.getByRole("button", { name: "Export" }))
    await waitFor(() =>
      expect(mockInvoke).toHaveBeenCalledWith("workspace_log_run_export", {
        context: "default",
        runId: MOCK_RUN_FAILED,
        workspaceId: "my-project",
        workspaceUid: "ws-001",
        invocationId: undefined,
      }),
    )
    expect(toasts.error).not.toHaveBeenCalled()
  })

  const openOkRun = async () => {
    const ui = mount({ ...base, pinnedRunId: MOCK_RUN_OK })
    await waitFor(() =>
      expect(ui.getByText("installed 12 packages")).toBeTruthy(),
    )
    return {
      ui,
      search: ui.getByLabelText("Search output") as HTMLInputElement,
      stream: ui.getByLabelText("Stream") as HTMLSelectElement,
      rows: () =>
        [...ui.container.querySelectorAll("[data-stream] > :last-child")].map(
          (cell) => cell.textContent,
        ),
    }
  }

  it("filters output by literal text, counts matching lines and clears", async () => {
    const { ui, search, rows } = await openOkRun()
    const all = rows()
    await fireEvent.input(search, { target: { value: "INSTALLED" } })
    await waitFor(() => expect(rows()).toEqual(["installed 12 packages"]))
    expect(ui.getByRole("status").textContent?.trim()).toBe(
      `Matching lines: 1 of ${all.length}`,
    )
    expect(ui.container.querySelector("mark")?.textContent).toBe("installed")

    await fireEvent.input(search, { target: { value: "packages|indented" } })
    await waitFor(() =>
      expect(ui.getByText("No output matches these filters.")).toBeTruthy(),
    )
    expect(ui.queryByText(/No output retained/)).toBeNull()

    await fireEvent.click(ui.getByRole("button", { name: "Clear" }))
    await waitFor(() => expect(rows()).toEqual(all))
    expect(search.value).toBe("")
    expect(document.activeElement).toBe(search)
    expect(ui.container.querySelector("mark")).toBeNull()
  })

  it("combines the stream filter with the selected step, leaving export whole", async () => {
    const ui = mount({
      ...base,
      pinnedRunId: MOCK_RUN_FAILED,
      pinnedInvocationId: MOCK_INV_POST_CREATE_FAILED,
    })
    await waitFor(() => expect(ui.getByText("npm install")).toBeTruthy())
    const stream = ui.getByLabelText("Stream") as HTMLSelectElement
    await fireEvent.change(stream, { target: { value: "stderr" } })
    await waitFor(() => expect(ui.queryByText("npm install")).toBeNull())
    expect(ui.getByText("<b>literal</b>")).toBeTruthy()

    await fireEvent.click(ui.getByRole("button", { name: "Export" }))
    await waitFor(() =>
      expect(mockInvoke).toHaveBeenCalledWith(
        "workspace_log_run_export",
        expect.objectContaining({
          invocationId: MOCK_INV_POST_CREATE_FAILED,
        }),
      ),
    )
    const [, request] = mockInvoke.mock.calls.find(
      (c) => c[0] === "workspace_log_run_export",
    ) as [string, Record<string, unknown>]
    expect(Object.keys(request).sort()).toEqual([
      "context",
      "invocationId",
      "runId",
      "workspaceId",
      "workspaceUid",
    ])
  })

  it("copies the unfiltered transcript", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    })
    const { ui, search, rows } = await openOkRun()
    await fireEvent.input(search, { target: { value: "installed" } })
    await waitFor(() => expect(rows()).toHaveLength(1))
    await fireEvent.click(ui.getByRole("button", { name: "Copy" }))
    expect(writeText.mock.calls[0][0]).toContain("no trailing newline")
  })

  it("starts the next run unfiltered", async () => {
    const { ui, search, stream } = await openOkRun()
    await fireEvent.input(search, { target: { value: "installed" } })
    await fireEvent.change(stream, { target: { value: "stdout" } })
    await fireEvent.change(ui.getByLabelText("Run"), {
      target: { value: MOCK_RUN_FAILED },
    })
    await waitFor(() => expect(ui.getByText("npm install")).toBeTruthy())
    expect((ui.getByLabelText("Search output") as HTMLInputElement).value).toBe(
      "",
    )
    expect((ui.getByLabelText("Stream") as HTMLSelectElement).value).toBe("all")
  })

  it("keeps filtering output that arrives while a run is live", async () => {
    const answer = mockInvoke.getMockImplementation()
    let polls = 0
    const arrival = Promise.withResolvers<void>()
    mockInvoke.mockImplementation(async (cmd, args) => {
      const result = await answer?.(cmd, args)
      if (cmd !== "workspace_log_run_read") return result
      const page = result as LogReadResponse
      const output = page.records.find((r) => r.kind === "output")
      polls++
      if (polls > 1) await arrival.promise
      return {
        ...page,
        run: { ...page.run, commandState: "running" },
        complete: false,
        hasMore: false,
        records:
          polls === 1
            ? page.records
            : [{ ...output, sequence: 1000, text: "\nlate install step\n" }],
      }
    })
    const { search, rows } = await openOkRun()
    await fireEvent.input(search, { target: { value: "install" } })
    await waitFor(() => expect(rows()).toEqual(["installed 12 packages"]))
    arrival.resolve()
    await waitFor(
      () =>
        expect(rows()).toEqual(["installed 12 packages", "late install step"]),
      { timeout: 4000 },
    )
    expect(search.value).toBe("install")
  }, 10_000)

  it("explains an empty history", async () => {
    mockInvoke.mockImplementation(async (cmd: string) =>
      cmd === "workspace_log_runs"
        ? { schemaVersion: 1, runs: [], hasMore: false }
        : undefined,
    )
    const ui = mount(base)
    await waitFor(() =>
      expect(ui.getByText(/No retained setup history/)).toBeTruthy(),
    )
  })
})
