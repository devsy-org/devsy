import { cleanup, fireEvent, render, screen } from "@testing-library/svelte"
import { afterEach, expect, it, vi } from "vitest"
import { poolSessions } from "$lib/ipc/commands.js"
import { poolStatusByRequest } from "$lib/ipc/pools.js"
import { validPoolName, validRequestId } from "$shared/pools.js"
import PoolsPage from "./PoolsPage.svelte"

vi.mock("$lib/ipc/commands.js", () => ({
  poolSessions: vi.fn(),
  logsOpen: vi.fn(),
  stateReload: vi.fn(),
}))

vi.mock("$lib/ipc/pools.js", () => ({
  poolStatusByRequest: vi.fn(),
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

it("validates exact request IDs by byte length and rejects controls", () => {
  for (const value of ["request 1", "--help", "é".repeat(128)])
    expect(validRequestId(value)).toBe(true)
  for (const value of ["", "x\n", "é".repeat(129), "\ud800"])
    expect(validRequestId(value)).toBe(false)
})

it("clears an old result when the request changes or lookup fails", async () => {
  const session = {
    pool: "jobs",
    id: "p-jobs-1",
    created: "2026-10-10T10:00:00Z",
    state: "deleted",
    exit_code: 0,
  }
  vi.mocked(poolSessions).mockResolvedValue({ sessions: [], truncated: true })
  vi.mocked(poolStatusByRequest)
    .mockResolvedValueOnce(session)
    .mockRejectedValueOnce(new Error("not found"))
  render(PoolsPage)
  await fireEvent.input(screen.getByLabelText("Pool name"), {
    target: { value: "jobs" },
  })
  await fireEvent.click(screen.getByText("Show sessions"))
  const input = await screen.findByLabelText("Find by exact request ID")
  await fireEvent.input(input, { target: { value: "first" } })
  await fireEvent.click(screen.getByText("Find session"))
  await screen.findByText("p-jobs-1")
  expect(screen.getByText(/Exit: 0/)).toBeTruthy()
  await fireEvent.input(input, { target: { value: "missing" } })
  expect(screen.queryByText("p-jobs-1")).toBeNull()
  await fireEvent.click(screen.getByText("Find session"))
  await screen.findByText(/Could not find session/)
  expect(screen.getByText(/partial list/)).toBeTruthy()
})

it("does not show a result for an earlier request while a lookup is in flight", async () => {
  const { promise, resolve } = Promise.withResolvers<{
    pool: string
    id: string
    created: string
    state: string
  }>()
  vi.mocked(poolSessions).mockResolvedValue({ sessions: [], truncated: false })
  vi.mocked(poolStatusByRequest).mockReturnValue(promise)
  render(PoolsPage)
  await fireEvent.input(screen.getByLabelText("Pool name"), {
    target: { value: "jobs" },
  })
  await fireEvent.click(screen.getByText("Show sessions"))
  const input = await screen.findByLabelText("Find by exact request ID")
  await fireEvent.input(input, { target: { value: "first" } })
  await fireEvent.click(screen.getByText("Find session"))
  await fireEvent.input(input, { target: { value: "second" } })
  resolve({
    pool: "jobs",
    id: "p-jobs-old",
    created: "2026-10-10T10:00:00Z",
    state: "busy",
  })
  await screen.findByText("Find session")
  expect(screen.queryByText("p-jobs-old")).toBeNull()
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
