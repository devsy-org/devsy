import { get } from "svelte/store"
import { afterEach, describe, expect, it, vi } from "vitest"
import {
  changeTerminalFontSize,
  DEFAULT_TERMINAL_FONT_SIZE,
  MAX_TERMINAL_FONT_SIZE,
  MIN_TERMINAL_FONT_SIZE,
  resetTerminalFontSize,
  terminalFontSize,
} from "./terminal-font.js"

afterEach(() => {
  vi.restoreAllMocks()
  resetTerminalFontSize()
})

describe("terminal font size", () => {
  it("stays within its limits and is remembered", () => {
    changeTerminalFontSize(100)
    expect(get(terminalFontSize)).toBe(MAX_TERMINAL_FONT_SIZE)
    changeTerminalFontSize(-100)
    expect(get(terminalFontSize)).toBe(MIN_TERMINAL_FONT_SIZE)
    expect(localStorage.getItem("devsy-terminal-font-size")).toBe(
      String(MIN_TERMINAL_FONT_SIZE),
    )
  })

  it("still changes when the size cannot be saved", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {})
    vi.spyOn(localStorage, "setItem").mockImplementation(() => {
      throw new Error("quota")
    })
    changeTerminalFontSize(1)
    expect(get(terminalFontSize)).toBe(DEFAULT_TERMINAL_FONT_SIZE + 1)
  })

  it("resets to the default", () => {
    changeTerminalFontSize(2)
    resetTerminalFontSize()
    expect(get(terminalFontSize)).toBe(DEFAULT_TERMINAL_FONT_SIZE)
  })
})
