import { type AppRoute, newWorkspaceRoute } from "./app-route.js"

const MAX_SOURCE_LENGTH = 2048

export function isLinkableSource(value: unknown): value is string {
  if (typeof value !== "string" || value.length > MAX_SOURCE_LENGTH) {
    return false
  }
  if (!/^https:\/\/(?!\/)[!-~]+$/.test(value) || /["'`<>\\?#]/.test(value)) {
    return false
  }
  if (/(^|[/:])\.\.([/@]|$)/.test(value)) return false
  if (value.slice("https://".length).split("/")[0].includes("@")) return false
  try {
    const url = new URL(value)
    return (
      url.username === "" &&
      url.password === "" &&
      url.hostname !== "" &&
      url.pathname.length > 1
    )
  } catch {
    return false
  }
}

export function openLinkSource(link: string): string | null {
  try {
    const url = new URL(link)
    if (url.protocol !== "devsy:" || url.hostname !== "open") return null
    const source = url.searchParams.get("source")
    return isLinkableSource(source) ? source : null
  } catch {
    return null
  }
}

export function openLinkRoute(link: string): AppRoute | undefined {
  const source = openLinkSource(link)
  if (!source) return undefined
  return `${newWorkspaceRoute()}&${new URLSearchParams({ source })}`
}
