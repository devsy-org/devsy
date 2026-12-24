import { fireEvent, render } from "@testing-library/svelte"
import { tick } from "svelte"
import { beforeEach, describe, expect, it, vi } from "vitest"

const expiryPrompts = vi.fn()
const expiryResolve = vi.fn()

vi.mock("$lib/ipc/commands.js", () => ({
  expiryPrompts: () => expiryPrompts(),
  expiryResolve: (...args: unknown[]) => expiryResolve(...args),
}))
vi.mock("$lib/ipc/events.js", () => ({
  onExpiryPrompts: vi.fn().mockResolvedValue(() => {}),
}))
vi.mock("$lib/stores/toasts.js", () => ({
  toasts: { error: vi.fn() },
}))

import ExpiryDialog from "./ExpiryDialog.svelte"

async function open(kind: string) {
  expiryPrompts.mockResolvedValue([
    { workspaceId: "ws", expiresAt: "2030-01-01T12:00:00Z", kind },
  ])
  const view = render(ExpiryDialog)
  await new Promise((resolve) => setTimeout(resolve, 0))
  await tick()
  return view
}

describe("ExpiryDialog", () => {
  beforeEach(() => {
    expiryResolve.mockReset().mockResolvedValue(undefined)
  })

  it("warns that unsaved work is lost and offers to extend", async () => {
    const { getByText, queryByText, unmount } = await open("expiring")
    expect(document.body.textContent).toContain("loses any unsaved work")
    expect(queryByText("Delete workspace")).toBeNull()
    await fireEvent.click(getByText("Extend 1 day"))
    expect(expiryResolve).toHaveBeenCalledWith("ws", "extend")
    unmount()
  })

  it("asks before deleting an expired workspace", async () => {
    const { getByText, unmount } = await open("expired")
    expect(expiryResolve).not.toHaveBeenCalled()
    await fireEvent.click(getByText("Delete workspace"))
    expect(expiryResolve).toHaveBeenCalledWith("ws", "delete")
    unmount()
  })
})
