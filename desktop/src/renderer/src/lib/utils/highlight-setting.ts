export function highlightSetting(root: HTMLElement, id: string): () => void {
  let marked: HTMLElement | null = null
  const observer = new MutationObserver(mark)

  function mark() {
    const found = root.querySelector<HTMLElement>(`#${CSS.escape(id)}`)
    const target =
      found?.tagName === "SECTION" ? found : (found?.parentElement ?? null)
    if (!target) return
    observer.disconnect()
    marked = target
    marked.dataset.settingHighlight = ""
    marked.scrollIntoView?.({ block: "center" })
  }

  observer.observe(root, { childList: true, subtree: true })
  mark()

  return () => {
    observer.disconnect()
    delete marked?.dataset.settingHighlight
  }
}
