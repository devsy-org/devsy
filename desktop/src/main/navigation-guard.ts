import type { WebContents } from "electron"

function withoutHash(value: string): string {
  return value.split("#", 1)[0]
}

function isWebLink(value: string): boolean {
  try {
    const { protocol } = new URL(value)
    return protocol === "https:" || protocol === "http:"
  } catch {
    return false
  }
}

export function guardNavigation(
  contents: WebContents,
  openExternal: (url: string) => Promise<void>,
): void {
  const openInBrowser = (url: string) => {
    if (isWebLink(url)) void openExternal(url).catch(() => {})
  }
  contents.setWindowOpenHandler(({ url }) => {
    openInBrowser(url)
    return { action: "deny" }
  })
  contents.on("will-navigate", (event, url) => {
    if (withoutHash(url) === withoutHash(contents.getURL())) return
    event.preventDefault()
    openInBrowser(url)
  })
}
