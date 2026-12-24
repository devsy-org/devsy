import { describe, expect, it, vi } from "vitest"
import { guardNavigation } from "../navigation-guard.js"

const APP_URL = "file:///app/renderer/index.html"

function guardedContents() {
  const openExternal = vi.fn(async () => {})
  const contents = {
    getURL: () => `${APP_URL}#/workspaces`,
    on: vi.fn(),
    setWindowOpenHandler: vi.fn(),
  }
  guardNavigation(contents as never, openExternal)
  const navigate = (url: string) => {
    const event = { preventDefault: vi.fn() }
    contents.on.mock.calls[0][1](event, url)
    return event.preventDefault
  }
  const open = (url: string) =>
    contents.setWindowOpenHandler.mock.calls[0][0]({ url })
  return { openExternal, navigate, open }
}

describe("guardNavigation", () => {
  it("opens web links in the browser instead of the app window", () => {
    const { openExternal, navigate } = guardedContents()

    expect(navigate("https://example.com/notes")).toHaveBeenCalledOnce()
    expect(openExternal).toHaveBeenCalledExactlyOnceWith(
      "https://example.com/notes",
    )
  })

  it("lets the app reload its own document", () => {
    const { openExternal, navigate } = guardedContents()

    expect(navigate(`${APP_URL}#/settings`)).not.toHaveBeenCalled()
    expect(openExternal).not.toHaveBeenCalled()
  })

  it("blocks other local files without opening them", () => {
    const { openExternal, navigate } = guardedContents()

    expect(navigate("file:///etc/passwd")).toHaveBeenCalledOnce()
    expect(openExternal).not.toHaveBeenCalled()
  })

  it("never creates a second app window", () => {
    const { openExternal, open } = guardedContents()

    expect(open("https://example.com")).toEqual({ action: "deny" })
    expect(openExternal).toHaveBeenCalledOnce()
  })
})
