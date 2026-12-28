import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"
import LoadError from "./LoadError.svelte"

const logsOpen = vi.fn(async () => {})
const stateReload = vi.fn(async () => {})

vi.mock("$lib/ipc/commands.js", () => ({
  logsOpen: () => logsOpen(),
  stateReload: () => stateReload(),
}))

const props = { title: "Could not load machines", message: "boom" }

describe("LoadError", () => {
  afterEach(cleanup)

  it("reloads and opens the logs folder", async () => {
    render(LoadError, { props })

    await fireEvent.click(screen.getByRole("button", { name: "Try again" }))
    await fireEvent.click(screen.getByRole("button", { name: "Open logs" }))

    await waitFor(() => expect(stateReload).toHaveBeenCalledOnce())
    expect(logsOpen).toHaveBeenCalledOnce()
  })

  it("uses the page's own retry when it has one", async () => {
    stateReload.mockClear()
    const onRetry = vi.fn()
    render(LoadError, { props: { ...props, onRetry } })

    await fireEvent.click(screen.getByRole("button", { name: "Try again" }))

    expect(onRetry).toHaveBeenCalledOnce()
    expect(stateReload).not.toHaveBeenCalled()
  })
})
