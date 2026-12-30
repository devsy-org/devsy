export type TerminalPlatform = "mac" | "windows" | "linux"

export type TerminalAction =
  | "find"
  | "copy"
  | "paste"
  | "font-larger"
  | "font-smaller"
  | "font-reset"

type KeyPress = Pick<
  KeyboardEvent,
  "key" | "ctrlKey" | "metaKey" | "shiftKey" | "altKey"
>

export function terminalPlatform(
  platform: string = navigator.platform,
): TerminalPlatform {
  if (platform.startsWith("Mac")) return "mac"
  if (platform.startsWith("Win")) return "windows"
  return "linux"
}

function fontAction(key: string, shift: boolean): TerminalAction | undefined {
  if (key === "=" || key === "+") return "font-larger"
  if (shift) return undefined
  if (key === "-") return "font-smaller"
  if (key === "0") return "font-reset"
  return undefined
}

function clipboardAction(
  key: string,
  shift: boolean,
  platform: TerminalPlatform,
  hasSelection: boolean,
): TerminalAction | undefined {
  if (key === "v" && (shift || platform === "windows")) return "paste"
  if (key !== "c") return undefined
  if (shift) return "copy"
  return platform === "windows" && hasSelection ? "copy" : undefined
}

export function terminalShortcut(
  event: KeyPress,
  platform: TerminalPlatform,
  hasSelection: boolean,
): TerminalAction | undefined {
  const mac = platform === "mac"
  const modifier = mac ? event.metaKey : event.ctrlKey
  const other = mac ? event.ctrlKey : event.metaKey
  if (!modifier || other || event.altKey) return undefined

  const key = event.key.toLowerCase()
  if (key === "f" && (mac || event.shiftKey)) return "find"

  const font = fontAction(key, event.shiftKey)
  if (font || mac) return font
  return clipboardAction(key, event.shiftKey, platform, hasSelection)
}

export function terminalShortcutLabel(
  action: TerminalAction,
  platform: TerminalPlatform = terminalPlatform(),
): string {
  const mac: Record<TerminalAction, string> = {
    find: "⌘F",
    copy: "⌘C",
    paste: "⌘V",
    "font-larger": "⌘+",
    "font-smaller": "⌘-",
    "font-reset": "⌘0",
  }
  const other: Record<TerminalAction, string> = {
    find: "Ctrl+Shift+F",
    copy: "Ctrl+Shift+C",
    paste: "Ctrl+Shift+V",
    "font-larger": "Ctrl++",
    "font-smaller": "Ctrl+-",
    "font-reset": "Ctrl+0",
  }
  return (platform === "mac" ? mac : other)[action]
}
