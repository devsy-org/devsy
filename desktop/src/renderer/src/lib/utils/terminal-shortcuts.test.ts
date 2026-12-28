import { describe, expect, it } from "vitest"
import { terminalPlatform, terminalShortcut } from "./terminal-shortcuts.js"

function press(key: string, modifiers: Partial<KeyboardEvent> = {}) {
  return {
    key,
    ctrlKey: false,
    metaKey: false,
    shiftKey: false,
    altKey: false,
    ...modifiers,
  }
}

const ctrl = { ctrlKey: true }
const ctrlShift = { ctrlKey: true, shiftKey: true }
const meta = { metaKey: true }

describe("terminalShortcut", () => {
  it("leaves shell control keys alone", () => {
    for (const key of ["c", "f", "k", "n", "r", "v"]) {
      expect(terminalShortcut(press(key, ctrl), "linux", false)).toBeUndefined()
    }
    expect(terminalShortcut(press("_", ctrlShift), "linux", false)).toBe(
      undefined,
    )
  })

  it("finds, copies and pastes with Ctrl+Shift off macOS", () => {
    expect(terminalShortcut(press("F", ctrlShift), "linux", false)).toBe("find")
    expect(terminalShortcut(press("C", ctrlShift), "linux", true)).toBe("copy")
    expect(terminalShortcut(press("V", ctrlShift), "linux", false)).toBe(
      "paste",
    )
  })

  it("copies with Ctrl+C on Windows only when text is selected", () => {
    expect(terminalShortcut(press("c", ctrl), "windows", true)).toBe("copy")
    expect(terminalShortcut(press("c", ctrl), "windows", false)).toBeUndefined()
    expect(terminalShortcut(press("c", ctrl), "linux", true)).toBeUndefined()
    expect(terminalShortcut(press("v", ctrl), "windows", false)).toBe("paste")
  })

  it("uses Command on macOS and leaves copy and paste to the system", () => {
    expect(terminalShortcut(press("f", meta), "mac", false)).toBe("find")
    expect(terminalShortcut(press("c", meta), "mac", true)).toBeUndefined()
    expect(terminalShortcut(press("f", ctrl), "mac", false)).toBeUndefined()
  })

  it("changes the font size", () => {
    expect(terminalShortcut(press("=", ctrl), "linux", false)).toBe(
      "font-larger",
    )
    expect(terminalShortcut(press("+", ctrlShift), "linux", false)).toBe(
      "font-larger",
    )
    expect(terminalShortcut(press("-", meta), "mac", false)).toBe(
      "font-smaller",
    )
    expect(terminalShortcut(press("0", ctrl), "windows", false)).toBe(
      "font-reset",
    )
  })

  it("detects the platform", () => {
    expect(terminalPlatform("MacIntel")).toBe("mac")
    expect(terminalPlatform("Win32")).toBe("windows")
    expect(terminalPlatform("Linux x86_64")).toBe("linux")
  })
})
