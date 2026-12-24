import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { workspaceLogLatestHooks } from "$lib/ipc/commands.js"
import { goto } from "$lib/router.js"
import FailedHookNotice from "./FailedHookNotice.svelte"

vi.mock("$lib/ipc/commands.js", () => ({ workspaceLogLatestHooks: vi.fn() }))
vi.mock("$lib/router.js", () => ({ goto: vi.fn() }))

const latest = vi.mocked(workspaceLogLatestHooks)
const failure = {
  runId: "run-1",
  invocationId: "step-1",
  hook: "postCreateCommand",
  exitCode: 7,
}

const base = { context: "default", workspaceId: "go" }

describe("FailedHookNotice", () => {
  beforeEach(() => latest.mockReset())
  afterEach(cleanup)

  it("names the failed hook and links to its output", async () => {
    latest.mockResolvedValue({ settled: true, failure })
    render(FailedHookNotice, { props: base })

    await screen.findByText("postCreateCommand failed (exit 7)")
    await fireEvent.click(screen.getByRole("button", { name: "View output" }))

    expect(goto).toHaveBeenCalledWith(
      "/workspaces/go?tab=logs&context=default&run=run-1&invocation=step-1",
    )
  })

  it("stays hidden while an operation is running", () => {
    render(FailedHookNotice, { props: { ...base, busy: true } })

    expect(latest).not.toHaveBeenCalled()
    expect(screen.queryByRole("status")).toBeNull()
  })

  it("shows nothing once the latest run succeeded", async () => {
    latest.mockResolvedValue({ settled: true })
    render(FailedHookNotice, { props: base })

    await waitFor(() => expect(latest).toHaveBeenCalled())

    expect(screen.queryByRole("status")).toBeNull()
  })
})
