import { fireEvent, render, screen, waitFor } from "@testing-library/svelte"
import { describe, expect, it, vi } from "vitest"

const mocks = vi.hoisted(() => ({ pick: vi.fn(), invoke: vi.fn() }))
vi.mock("$lib/ipc/commands.js", () => ({ openDirectoryDialog: mocks.pick }))
vi.mock("$lib/ipc/bridge.js", () => ({ invoke: mocks.invoke }))

import EvidencePage from "./EvidencePage.svelte"

describe("evidence page", () => {
  it("clears the verdict on edits and ignores a stale response", async () => {
    mocks.pick.mockResolvedValue("/repo")
    const pending = Promise.withResolvers<unknown>()
    mocks.invoke.mockReturnValue(pending.promise)
    render(EvidencePage)
    await fireEvent.click(
      screen.getByRole("button", { name: "Choose repository" }),
    )
    await fireEvent.input(screen.getByLabelText("Goal ID"), {
      target: { value: "first" },
    })
    await fireEvent.click(
      screen.getByRole("button", { name: "Verify evidence" }),
    )
    await fireEvent.input(screen.getByLabelText("Goal ID"), {
      target: { value: "second" },
    })
    pending.resolve({ status: "delivered", outcome: "delivered", problems: [] })
    await waitFor(() =>
      expect(screen.queryByText("Evidence matches · Delivered")).toBeNull(),
    )
    mocks.invoke.mockResolvedValue({
      status: "delivered",
      outcome: "delivered",
      problems: [],
    })
    await fireEvent.click(
      screen.getByRole("button", { name: "Verify evidence" }),
    )
    await screen.findByText("Evidence matches · Delivered")
    await fireEvent.input(
      screen.getByLabelText("Required full commit (optional)"),
      { target: { value: "a" } },
    )
    expect(screen.queryByText("Evidence matches · Delivered")).toBeNull()
    await fireEvent.input(
      screen.getByLabelText("Required full commit (optional)"),
      { target: { value: "" } },
    )
    await fireEvent.click(
      screen.getByRole("button", { name: "Verify evidence" }),
    )
    await screen.findByText("Evidence matches · Delivered")
    mocks.pick.mockResolvedValue("/other")
    await fireEvent.click(
      screen.getByRole("button", { name: "Choose repository" }),
    )
    expect(screen.queryByText("Evidence matches · Delivered")).toBeNull()
  })
})
