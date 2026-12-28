import { writable } from "svelte/store"
import { contextList } from "$lib/ipc/commands.js"
import { onContextsChanged } from "$lib/ipc/events.js"
import type { UnlistenFn } from "$lib/ipc/types.js"
import type { Context } from "$lib/types/index.js"

export const contexts = writable<Context[]>([])
export const activeContext = writable<string>("")
export const contextsLoading = writable(true)
export const contextsLoadError = writable<string | undefined>(undefined)

let unlisten: UnlistenFn | null = null

export async function refreshContexts() {
  try {
    const result = await contextList()
    contexts.set(result.contexts)
    activeContext.set(result.activeContext)
  } catch {
    // IPC not available
  }
}

export async function initContexts() {
  contextsLoading.set(true)
  try {
    const result = await contextList()
    contexts.set(result.contexts)
    activeContext.set(result.activeContext)
  } catch {
    // IPC not available
  } finally {
    contextsLoading.set(false)
  }

  try {
    unlisten = await onContextsChanged((updated, active, loadError) => {
      contextsLoadError.set(loadError)
      contexts.set(updated)
      activeContext.set(active)
    })
  } catch {
    // Event listener setup failed
  }
}

export function destroyContexts() {
  if (unlisten) {
    unlisten()
    unlisten = null
  }
}
