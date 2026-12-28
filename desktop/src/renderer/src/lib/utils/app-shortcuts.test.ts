import { describe, expect, it } from "vitest"
import {
  appShortcut,
  appShortcutList,
  routeShortcutLabel,
} from "./app-shortcuts.js"

const press = (key: string, modifiers: Partial<KeyboardEvent> = {}) => ({
  key,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  ...modifiers,
})

describe("appShortcut", () => {
  it("uses Command on macOS and Control elsewhere", () => {
    expect(appShortcut(press("k", { metaKey: true }), true)).toEqual({
      type: "palette",
    })
    expect(appShortcut(press("k", { ctrlKey: true }), false)).toEqual({
      type: "palette",
    })
    expect(appShortcut(press("n", { ctrlKey: true }), true)).toBeUndefined()
    expect(appShortcut(press("n", { metaKey: true }), false)).toBeUndefined()
  })

  it("maps keys to pages", () => {
    const route = (key: string) =>
      appShortcut(press(key, { ctrlKey: true }), false)
    expect(route("N")).toEqual({
      type: "navigate",
      route: "/workspaces?create=true",
    })
    expect(route("2")).toEqual({ type: "navigate", route: "/workspaces" })
    expect(route(",")).toEqual({ type: "navigate", route: "/settings" })
    expect(route("0")).toEqual({ type: "navigate", route: "/settings" })
  })

  it("leaves AltGr characters alone", () => {
    const altGr = press("2", { ctrlKey: true, altKey: true })
    expect(appShortcut(altGr, false)).toBeUndefined()
  })

  it("labels shortcuts for the platform", () => {
    expect(routeShortcutLabel("/", true)).toBe("⌘1")
    expect(routeShortcutLabel("/workspaces?create=true", false)).toBe("Ctrl+N")
    expect(appShortcutList(true)[0].keys).toBe("⌘K")
  })
})
