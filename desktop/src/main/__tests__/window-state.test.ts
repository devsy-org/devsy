import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { BrowserWindow } from "electron"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  DEFAULT_WINDOW_STATE,
  parseWindowState,
  resolveWindowPlacement,
  trackWindowState,
  WindowStateStore,
} from "../window-state.js"

const laptop = { x: 0, y: 0, width: 1440, height: 860 }
const external = { x: 1440, y: 0, width: 2560, height: 1400 }
const saved = {
  x: 1600,
  y: 100,
  width: 1800,
  height: 1100,
  maximized: false,
}

let directory: string

beforeEach(() => {
  directory = mkdtempSync(join(tmpdir(), "devsy-window-"))
})

afterEach(() => {
  rmSync(directory, { recursive: true, force: true })
  vi.useRealTimers()
})

describe("parseWindowState", () => {
  it("falls back to the default for unusable values", () => {
    expect(parseWindowState(null)).toEqual(DEFAULT_WINDOW_STATE)
    expect(parseWindowState({ width: -1, height: 500 })).toEqual(
      DEFAULT_WINDOW_STATE,
    )
    expect(parseWindowState({ width: "900", height: 500 })).toEqual(
      DEFAULT_WINDOW_STATE,
    )
  })
})

describe("resolveWindowPlacement", () => {
  it("keeps a window on the monitor it was left on", () => {
    expect(resolveWindowPlacement(saved, [laptop, external])).toMatchObject(
      saved,
    )
  })

  it("centers and shrinks a window whose monitor is gone", () => {
    expect(resolveWindowPlacement(saved, [laptop])).toMatchObject({
      x: undefined,
      y: undefined,
      width: 1440,
      height: 860,
    })
  })

  it("recovers a window whose title bar is out of reach", () => {
    const above = { ...saved, x: 100, y: -200, width: 800, height: 600 }
    expect(resolveWindowPlacement(above, [laptop]).y).toBeUndefined()
  })

  it("keeps a window that hangs partly off the side", () => {
    const hanging = { ...saved, x: -400, y: 50, width: 800, height: 600 }
    expect(resolveWindowPlacement(hanging, [laptop]).x).toBe(-400)
  })

  it("shrinks the default to fit a small display", () => {
    const small = { x: 0, y: 0, width: 1280, height: 680 }
    expect(resolveWindowPlacement(DEFAULT_WINDOW_STATE, [small])).toMatchObject(
      { width: 1200, height: 680, minWidth: 640, minHeight: 480 },
    )
  })

  it("lowers the minimum on a display smaller than it", () => {
    const tiny = { x: 0, y: 0, width: 600, height: 400 }
    expect(resolveWindowPlacement(DEFAULT_WINDOW_STATE, [tiny])).toMatchObject({
      width: 600,
      height: 400,
      minWidth: 600,
      minHeight: 400,
    })
  })
})

describe("WindowStateStore", () => {
  it("reads back what it saved", () => {
    const file = join(directory, "window-state.json")
    new WindowStateStore(file).save(saved)
    expect(new WindowStateStore(file).get()).toEqual(saved)
  })

  it("ignores a corrupt file", () => {
    const file = join(directory, "window-state.json")
    writeFileSync(file, "{")
    expect(new WindowStateStore(file).get()).toEqual(DEFAULT_WINDOW_STATE)
  })

  it("reports a failed write without throwing", () => {
    const onError = vi.fn()
    const store = new WindowStateStore(join(directory, "no", "file"), onError)
    store.save(saved)
    expect(onError).toHaveBeenCalled()
  })
})

describe("trackWindowState", () => {
  function fakeWindow() {
    const listeners = new Map<string, () => void>()
    const flags = { maximized: false, minimized: false, fullScreen: false }
    const window = {
      on: (event: string, listener: () => void) => {
        listeners.set(event, listener)
      },
      isDestroyed: () => false,
      isMaximized: () => flags.maximized,
      isMinimized: () => flags.minimized,
      isFullScreen: () => flags.fullScreen,
      getNormalBounds: () => ({ x: 10, y: 20, width: 900, height: 600 }),
    } as unknown as BrowserWindow
    return { window, flags, emit: (event: string) => listeners.get(event)?.() }
  }

  it("saves once after a burst of resizes", () => {
    vi.useFakeTimers()
    const store = new WindowStateStore(join(directory, "state.json"))
    const save = vi.spyOn(store, "save")
    const { window, emit } = fakeWindow()
    trackWindowState(window, store)
    emit("resize")
    emit("move")
    emit("resize")
    vi.advanceTimersByTime(500)
    expect(save).toHaveBeenCalledTimes(1)
    expect(store.get()).toMatchObject({ x: 10, width: 900, maximized: false })
  })

  it("remembers maximized while the window is minimized", () => {
    const store = new WindowStateStore(join(directory, "state.json"))
    const { window, flags, emit } = fakeWindow()
    trackWindowState(window, store)
    flags.maximized = true
    emit("hide")
    flags.maximized = false
    flags.minimized = true
    emit("close")
    expect(store.get().maximized).toBe(true)
  })
})
