<script lang="ts">
import { onDestroy } from "svelte"
import { ChevronDown, ChevronUp, X } from "@lucide/svelte"
import type { ISearchOptions, SearchAddon } from "@xterm/addon-search"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"

let {
  addon,
  focusRequest,
  onShortcut,
  onClose,
}: {
  addon: SearchAddon
  focusRequest: number
  onShortcut: (event: KeyboardEvent) => boolean
  onClose: () => void
} = $props()

const options: ISearchOptions = {
  decorations: {
    matchBackground: "#7c6f3a",
    matchOverviewRuler: "#d6b64c",
    activeMatchBackground: "#b4560f",
    activeMatchColorOverviewRuler: "#f97316",
  },
}

let query = $state("")
let inputEl: HTMLInputElement | null = $state(null)
let resultIndex = $state(-1)
let resultCount = $state(0)

let status = $derived.by(() => {
  if (!query) return ""
  if (resultCount === 0) return "No results"
  if (resultIndex === -1) return `${resultCount} results`
  return `${resultIndex + 1} of ${resultCount}`
})

$effect(() => {
  const subscription = addon.onDidChangeResults((result) => {
    resultIndex = result.resultIndex
    resultCount = result.resultCount
  })
  return () => subscription.dispose()
})

$effect(() => {
  if (focusRequest && inputEl) {
    inputEl.focus()
    inputEl.select()
  }
})

function search(direction: "next" | "previous") {
  if (!query) {
    addon.clearDecorations()
    resultCount = 0
    return
  }
  if (direction === "next") {
    addon.findNext(query, options)
  } else {
    addon.findPrevious(query, options)
  }
}

function handleKeydown(event: KeyboardEvent) {
  if (event.key === "Enter") {
    event.preventDefault()
    search(event.shiftKey ? "next" : "previous")
  } else if (!["c", "v"].includes(event.key.toLowerCase())) {
    onShortcut(event)
  }
}

function handleEscape(event: KeyboardEvent) {
  if (event.key !== "Escape") return
  event.preventDefault()
  event.stopPropagation()
  onClose()
}

onDestroy(() => addon.clearDecorations())
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="bg-popover text-popover-foreground ring-foreground/10 absolute top-2 right-4 z-10 flex items-center gap-1 rounded-lg p-1 shadow-md ring-1"
  role="search"
  onkeydown={handleEscape}
>
  <Input
    bind:ref={inputEl}
    bind:value={query}
    class="h-7 w-48"
    placeholder="Find in output"
    aria-label="Find in output"
    oninput={() => search("previous")}
    onkeydown={handleKeydown}
  />
  <span class="min-w-16 px-1 text-center text-xs text-muted-foreground" aria-live="polite">{status}</span>
  <Button variant="ghost" size="icon-sm" onclick={() => search("previous")} title="Previous match (Enter)" aria-label="Previous match">
    <ChevronUp class="h-4 w-4" />
  </Button>
  <Button variant="ghost" size="icon-sm" onclick={() => search("next")} title="Next match (Shift+Enter)" aria-label="Next match">
    <ChevronDown class="h-4 w-4" />
  </Button>
  <Button variant="ghost" size="icon-sm" onclick={onClose} title="Close (Esc)" aria-label="Close find">
    <X class="h-4 w-4" />
  </Button>
</div>
