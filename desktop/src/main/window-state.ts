import { readFileSync, renameSync, writeFileSync } from "node:fs"
import type { BrowserWindow, Rectangle } from "electron"

export interface WindowState {
  x?: number
  y?: number
  width: number
  height: number
  maximized: boolean
}

export interface WindowPlacement extends WindowState {
  minWidth: number
  minHeight: number
}

export const DEFAULT_WINDOW_STATE: WindowState = {
  width: 1200,
  height: 800,
  maximized: false,
}
export const MIN_WINDOW_SIZE = { width: 640, height: 480 }

const TITLE_BAR_HEIGHT = 32
const GRABBABLE_WIDTH = 100
const GRABBABLE_HEIGHT = 16
const SAVE_DELAY_MS = 500

export function parseWindowState(raw: unknown): WindowState {
  const input = (typeof raw === "object" && raw !== null ? raw : {}) as Record<
    string,
    unknown
  >
  const whole = (value: unknown): number | undefined =>
    typeof value === "number" && Number.isFinite(value)
      ? Math.round(value)
      : undefined
  const width = whole(input.width) ?? 0
  const height = whole(input.height) ?? 0
  if (width <= 0 || height <= 0) return DEFAULT_WINDOW_STATE
  return {
    x: whole(input.x),
    y: whole(input.y),
    width,
    height,
    maximized: input.maximized === true,
  }
}

function overlap(
  start: number,
  length: number,
  areaStart: number,
  areaLength: number,
): number {
  return (
    Math.min(start + length, areaStart + areaLength) -
    Math.max(start, areaStart)
  )
}

function fitTo(state: WindowState, area: Rectangle): WindowPlacement {
  const minWidth = Math.min(MIN_WINDOW_SIZE.width, area.width)
  const minHeight = Math.min(MIN_WINDOW_SIZE.height, area.height)
  return {
    ...state,
    width: Math.max(minWidth, Math.min(state.width, area.width)),
    height: Math.max(minHeight, Math.min(state.height, area.height)),
    minWidth,
    minHeight,
  }
}

export function resolveWindowPlacement(
  state: WindowState,
  workAreas: readonly [Rectangle, ...Rectangle[]],
): WindowPlacement {
  const { x, y } = state
  if (x !== undefined && y !== undefined) {
    for (const area of workAreas) {
      const fitted = fitTo(state, area)
      if (
        overlap(x, fitted.width, area.x, area.width) >= GRABBABLE_WIDTH &&
        overlap(y, TITLE_BAR_HEIGHT, area.y, area.height) >= GRABBABLE_HEIGHT
      ) {
        return fitted
      }
    }
  }
  return { ...fitTo(state, workAreas[0]), x: undefined, y: undefined }
}

export class WindowStateStore {
  private state: WindowState | undefined

  constructor(
    private readonly filePath: string,
    private readonly onError: (error: unknown) => void = () => {},
  ) {}

  get(): WindowState {
    if (this.state) return this.state
    try {
      this.state = parseWindowState(
        JSON.parse(readFileSync(this.filePath, "utf-8")),
      )
    } catch {
      this.state = DEFAULT_WINDOW_STATE
    }
    return this.state
  }

  save(next: WindowState): void {
    this.state = next
    try {
      const tmp = `${this.filePath}.tmp`
      writeFileSync(tmp, JSON.stringify(next))
      renameSync(tmp, this.filePath)
    } catch (error) {
      this.onError(error)
    }
  }
}

export function trackWindowState(
  window: BrowserWindow,
  store: WindowStateStore,
): void {
  let timer: NodeJS.Timeout | undefined

  const save = (): void => {
    clearTimeout(timer)
    if (window.isDestroyed()) return
    const keepMaximized = window.isMinimized() || window.isFullScreen()
    store.save({
      ...window.getNormalBounds(),
      maximized: keepMaximized ? store.get().maximized : window.isMaximized(),
    })
  }
  const scheduleSave = (): void => {
    clearTimeout(timer)
    timer = setTimeout(save, SAVE_DELAY_MS)
  }

  window.on("resize", scheduleSave)
  window.on("move", scheduleSave)
  window.on("maximize", scheduleSave)
  window.on("unmaximize", scheduleSave)
  window.on("hide", save)
  window.on("close", save)
  window.on("closed", () => clearTimeout(timer))
}
