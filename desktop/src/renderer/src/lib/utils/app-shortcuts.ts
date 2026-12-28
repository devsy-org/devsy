import { newWorkspaceRoute, settingsRoute } from "$shared/app-route.js"

export const isMac =
  typeof navigator !== "undefined" &&
  /Mac|iPod|iPhone|iPad/.test(navigator.platform)

export type AppShortcut =
  | { type: "palette" }
  | { type: "navigate"; route: string }

type KeyPress = Pick<KeyboardEvent, "key" | "ctrlKey" | "metaKey" | "altKey">

const NAVIGATION = [
  { key: "n", route: newWorkspaceRoute(), label: "New workspace" },
  { key: "1", route: "/", label: "Go to Inbox" },
  { key: "2", route: "/workspaces", label: "Go to Workspaces" },
  { key: "3", route: "/terminals", label: "Go to Terminals" },
  { key: ",", route: settingsRoute(), label: "Open Settings" },
]

export function appShortcut(
  event: KeyPress,
  mac: boolean = isMac,
): AppShortcut | undefined {
  const modifier = mac ? event.metaKey : event.ctrlKey
  const other = mac ? event.ctrlKey : event.metaKey
  if (!modifier || other || event.altKey) return undefined
  const key = event.key.toLowerCase()
  if (key === "k") return { type: "palette" }
  if (key === "0") return { type: "navigate", route: settingsRoute() }
  const target = NAVIGATION.find((entry) => entry.key === key)
  return target ? { type: "navigate", route: target.route } : undefined
}

export function shortcutLabel(key: string, mac: boolean = isMac): string {
  return `${mac ? "⌘" : "Ctrl+"}${key.toUpperCase()}`
}

export function routeShortcutLabel(
  route: string,
  mac: boolean = isMac,
): string | undefined {
  const target = NAVIGATION.find((entry) => entry.route === route)
  return target ? shortcutLabel(target.key, mac) : undefined
}

export function appShortcutList(mac: boolean = isMac) {
  return [
    { action: "Open command palette", keys: shortcutLabel("k", mac) },
    ...NAVIGATION.map((entry) => ({
      action: entry.label,
      keys: shortcutLabel(entry.key, mac),
    })),
    { action: "Show or hide the sidebar", keys: shortcutLabel("b", mac) },
    { action: "Save provider settings", keys: shortcutLabel("s", mac) },
    { action: "Close dialogs and the palette", keys: "Esc" },
  ]
}
