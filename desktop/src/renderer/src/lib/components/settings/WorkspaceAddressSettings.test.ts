import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import WorkspaceAddressSettings from "./WorkspaceAddressSettings.svelte"

const status = vi.fn()
const set = vi.fn()

vi.mock("$lib/ipc/commands.js", () => ({
  addressesHttpsStatus: () => status(),
  addressesHttpsSet: (enabled: boolean) => set(enabled),
}))

const name = "Use HTTPS for workspace addresses"

describe("WorkspaceAddressSettings", () => {
  afterEach(cleanup)
  beforeEach(() => {
    status.mockReset().mockResolvedValue(false)
    set.mockReset().mockResolvedValue(undefined)
  })

  it("turns HTTPS on and shows the new state", async () => {
    status.mockResolvedValueOnce(false).mockResolvedValue(true)
    render(WorkspaceAddressSettings)
    const toggle = screen.getByRole("switch", { name })
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false))
    await fireEvent.click(toggle)
    await waitFor(() =>
      expect(toggle.getAttribute("aria-checked")).toBe("true"),
    )
    expect(set).toHaveBeenCalledWith(true)
  })

  it("stays off when the system refuses", async () => {
    set.mockRejectedValue(new Error("cancelled"))
    render(WorkspaceAddressSettings)
    const toggle = screen.getByRole("switch", { name })
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false))
    await fireEvent.click(toggle)
    await waitFor(() => expect(set).toHaveBeenCalled())
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false))
    expect(toggle.getAttribute("aria-checked")).toBe("false")
  })

  it("offers a retry when the status cannot be read", async () => {
    status.mockRejectedValueOnce(new Error("no cli")).mockResolvedValue(true)
    render(WorkspaceAddressSettings)
    const retry = await screen.findByRole("button", { name: "Retry" })
    const toggle = screen.getByRole("switch", { name })
    expect(toggle.hasAttribute("disabled")).toBe(true)
    await fireEvent.click(retry)
    await waitFor(() =>
      expect(toggle.getAttribute("aria-checked")).toBe("true"),
    )
  })
})
