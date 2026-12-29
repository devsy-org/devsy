import { cleanup, fireEvent, render, screen } from "@testing-library/svelte"
import { afterEach, expect, it, vi } from "vitest"
import { poolSessions } from "$lib/ipc/commands.js"
import { validPoolName } from "$shared/pools.js"
import PoolsPage from "./PoolsPage.svelte"

vi.mock("$lib/ipc/commands.js", () => ({
  poolSessions: vi.fn(),
  logsOpen: vi.fn(),
  stateReload: vi.fn(),
}))

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

it("accepts single characters and the longest pool name but not paths or flags", () => {
  for (const value of ["1", "build-jobs", "a".repeat(32)])
    expect(validPoolName(value)).toBe(true)
  for (const value of ["", "--help", "pool-", "a/b", "Dev", "a".repeat(33)])
    expect(validPoolName(value)).toBe(false)
})

it("finds matches beyond the visible page and clears the filter for a different pool", async () => {
  const sessions = Array.from({ length: 51 }, (_, index) => ({
    pool: "jobs",
    id: `p-jobs-${index}`,
    created: "2026-10-10T10:00:00Z",
    state: "deleted",
    end_reason: index === 50 ? "interrupted" : "completed",
  }))
  vi.mocked(poolSessions)
    .mockResolvedValueOnce({ sessions, truncated: false })
    .mockResolvedValueOnce({
      sessions: [{ ...sessions[0], pool: "build", id: "p-build-1" }],
      truncated: false,
    })
  render(PoolsPage)
  const input = screen.getByLabelText("Pool name")
  await fireEvent.input(input, { target: { value: "jobs" } })
  await fireEvent.click(screen.getByText("Show sessions"))
  await screen.findByText("p-jobs-0")
  expect(screen.queryByText("p-jobs-50")).toBeNull()
  await fireEvent.input(screen.getByRole("searchbox"), {
    target: { value: "INTERRUPTED" },
  })
  expect(screen.getByText("p-jobs-50")).toBeTruthy()
  expect(screen.queryByText("p-jobs-0")).toBeNull()
  await fireEvent.input(input, { target: { value: "build" } })
  await fireEvent.click(screen.getByText("Show sessions"))
  await screen.findByText("p-build-1")
  expect(screen.queryByText("p-jobs-50")).toBeNull()
})
