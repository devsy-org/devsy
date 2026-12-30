import { writable } from "svelte/store"

const STORAGE_KEY = "devsy-terminal-font-size"

export const DEFAULT_TERMINAL_FONT_SIZE = 14
export const MIN_TERMINAL_FONT_SIZE = 8
export const MAX_TERMINAL_FONT_SIZE = 32

function clamp(size: number): number {
  return Math.min(
    MAX_TERMINAL_FONT_SIZE,
    Math.max(MIN_TERMINAL_FONT_SIZE, Math.round(size)),
  )
}

function stored(): number {
  if (typeof localStorage === "undefined") return DEFAULT_TERMINAL_FONT_SIZE
  const value = Number(localStorage.getItem(STORAGE_KEY) ?? Number.NaN)
  return Number.isFinite(value) ? clamp(value) : DEFAULT_TERMINAL_FONT_SIZE
}

export const terminalFontSize = writable(stored())

function apply(size: number): number {
  const next = clamp(size)
  try {
    localStorage.setItem(STORAGE_KEY, String(next))
  } catch (error) {
    console.warn("Failed to save the terminal font size:", error)
  }
  return next
}

export function changeTerminalFontSize(delta: number) {
  terminalFontSize.update((size) => apply(size + delta))
}

export function resetTerminalFontSize() {
  terminalFontSize.set(apply(DEFAULT_TERMINAL_FONT_SIZE))
}
