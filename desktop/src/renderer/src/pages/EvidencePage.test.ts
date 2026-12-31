import "@testing-library/jest-dom/vitest"
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

const mocks = vi.hoisted(() => ({
  pick: vi.fn(),
  discover: vi.fn(),
  verify: vi.fn(),
  bundle: vi.fn(),
}))
vi.mock("$lib/ipc/commands.js", () => ({ openDirectoryDialog: mocks.pick }))
vi.mock("$lib/ipc/bridge.js", () => ({
  invoke: async (channel: string, args: unknown) => {
    if (channel === "evidence_discover") return mocks.discover(args)
    if (channel === "evidence_verify") return mocks.verify(args)
    if (channel === "evidence_bundle") return mocks.bundle(args)
  },
}))

import EvidencePage from "./EvidencePage.svelte"

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

describe("evidence page", () => {
  it("ignores a late discovery after changing repositories and keeps manual entry", async () => {
    const pending = Promise.withResolvers<{ goalIds: string[] }>()
    mocks.pick.mockResolvedValueOnce("/first").mockResolvedValueOnce("/other")
    mocks.discover
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce({ goalIds: [] })
    render(EvidencePage)
    const choose = screen.getByRole("button", { name: "Choose repository" })
    const goal = screen.getByLabelText("Goal ID")
    await fireEvent.click(choose)
    await screen.findByText(/Looking for local evidence/)
    await fireEvent.input(goal, { target: { value: "first-manual" } })
    await fireEvent.click(choose)
    await screen.findByText(/No saved evidence refs found/)
    expect(goal).toHaveValue("")
    await fireEvent.input(goal, { target: { value: "other-manual" } })
    pending.resolve({ goalIds: ["old"] })
    await pending.promise
    expect(screen.queryByLabelText("Saved goal")).not.toBeInTheDocument()
    expect(goal).toHaveValue("other-manual")
  })

  it("clears the verdict on edits and ignores a stale response", async () => {
    mocks.pick.mockResolvedValue("/repo")
    mocks.discover.mockResolvedValue({ goalIds: [] })
    const pending = Promise.withResolvers<unknown>()
    mocks.verify.mockReturnValue(pending.promise)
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
    mocks.verify.mockResolvedValue({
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
    await screen.findByText("/other")
    expect(screen.queryByText("Evidence matches · Delivered")).toBeNull()
  })

  it("only suggests fetching history for a shallow repository", async () => {
    mocks.pick.mockResolvedValue("/repo")
    mocks.discover.mockResolvedValue({ goalIds: [] })
    mocks.verify.mockResolvedValue({
      status: "delivered",
      outcome: "delivered",
      problems: [],
    })
    mocks.bundle
      .mockResolvedValueOnce({ status: "shallow" })
      .mockRejectedValueOnce(new Error("file exists"))
      .mockResolvedValueOnce({ status: "canceled" })
    render(EvidencePage)
    await fireEvent.click(
      screen.getByRole("button", { name: "Choose repository" }),
    )
    await screen.findByText("/repo")
    await fireEvent.input(screen.getByLabelText("Goal ID"), {
      target: { value: "goal" },
    })
    await fireEvent.input(
      screen.getByLabelText("Required full commit (optional)"),
      {
        target: { value: "a".repeat(40) },
      },
    )
    await fireEvent.click(
      screen.getByRole("button", { name: "Verify evidence" }),
    )
    const save = await screen.findByRole("button", {
      name: "Save private bundle",
    })
    await fireEvent.click(save)
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "git fetch --unshallow",
    )
    await fireEvent.click(save)
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "choose a new file",
    )
    expect(screen.queryByText(/unshallow/)).toBeNull()
    await fireEvent.click(save)
    await waitFor(() => expect(save).toBeEnabled())
    expect(screen.queryByRole("alert")).toBeNull()
  })

  it("does not show a late save result after editing and re-verifying", async () => {
    mocks.pick.mockResolvedValue("/repo")
    mocks.discover.mockResolvedValue({ goalIds: [] })
    mocks.verify.mockResolvedValue({
      status: "delivered",
      outcome: "delivered",
      problems: [],
    })
    const pending = Promise.withResolvers<unknown>()
    mocks.bundle.mockReturnValue(pending.promise)
    render(EvidencePage)
    await fireEvent.click(
      screen.getByRole("button", { name: "Choose repository" }),
    )
    await screen.findByText("/repo")
    await fireEvent.input(screen.getByLabelText("Goal ID"), {
      target: { value: "goal" },
    })
    const commit = screen.getByLabelText("Required full commit (optional)")
    await fireEvent.input(commit, { target: { value: "a".repeat(40) } })
    const verify = screen.getByRole("button", { name: "Verify evidence" })
    await fireEvent.click(verify)
    await fireEvent.click(
      await screen.findByRole("button", { name: "Save private bundle" }),
    )
    await fireEvent.input(commit, { target: { value: "b".repeat(40) } })
    await fireEvent.click(verify)
    await screen.findByRole("button", { name: "Saving…" })
    pending.resolve({ status: "saved", path: "/old.bundle" })
    await screen.findByRole("button", { name: "Save private bundle" })
    expect(screen.queryByText(/Saved private bundle to/)).toBeNull()
  })
})
