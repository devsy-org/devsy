import type { FitAddon } from "@xterm/addon-fit"
import type { SearchAddon } from "@xterm/addon-search"
import type { Terminal } from "@xterm/xterm"

export interface TerminalInstance {
  term: Terminal
  fitAddon: FitAddon
  searchAddon: SearchAddon
  host: HTMLElement
  openSearch?: () => void
  onExit?: (exitCode?: number, signal?: number) => void
  unlistenOutput?: () => void
  unlistenExit?: () => void
  unsubscribeTheme?: () => void
  disposeOscHandler?: () => void
  onGpgForwardFailed?: (reason: string) => void
}

const instances = new Map<string, TerminalInstance>()

export function getTerminalInstance(
  sessionId: string,
): TerminalInstance | undefined {
  return instances.get(sessionId)
}

export function setTerminalInstance(
  sessionId: string,
  instance: TerminalInstance,
): void {
  instances.set(sessionId, instance)
}

export function destroyTerminalInstance(sessionId: string): void {
  const instance = instances.get(sessionId)
  if (instance) {
    instance.unlistenOutput?.()
    instance.unlistenExit?.()
    instance.unsubscribeTheme?.()
    instance.disposeOscHandler?.()
    instance.term.dispose()
    instances.delete(sessionId)
  }
}

export function hasTerminalInstance(sessionId: string): boolean {
  return instances.has(sessionId)
}
