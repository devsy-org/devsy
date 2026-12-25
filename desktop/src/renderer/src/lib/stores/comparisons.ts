import { derived, writable } from "svelte/store"
import { compareList } from "$lib/ipc/commands.js"
import type { Comparison } from "$shared/compare.js"
import { activeContext } from "./contexts.js"
import { workspaces } from "./workspaces.js"

const REFRESH_MS = 5_000

export const comparisons = writable<Comparison[]>([])
export const comparisonsReady = writable(true)

let timer: ReturnType<typeof setInterval> | undefined
let stopContext: (() => void) | undefined
let generation = 0

export async function refreshComparisons(): Promise<void> {
  const requested = generation
  try {
    const list = await compareList()
    if (requested === generation) comparisons.set(list)
  } catch {
    return
  } finally {
    if (requested === generation) comparisonsReady.set(true)
  }
}

export function initComparisons(): void {
  destroyComparisons()
  comparisonsReady.set(false)
  let context = ""
  stopContext = activeContext.subscribe((next) => {
    const switched = context !== "" && next !== context
    context = next
    if (!switched) return
    generation++
    comparisons.set([])
    comparisonsReady.set(false)
    void refreshComparisons()
  })
  void refreshComparisons()
  timer = setInterval(() => void refreshComparisons(), REFRESH_MS)
}

export function destroyComparisons(): void {
  clearInterval(timer)
  timer = undefined
  stopContext?.()
  stopContext = undefined
}

export const candidateWorkspaces = derived(comparisons, ($comparisons) => {
  const owners: Record<string, string> = {}
  for (const comparison of $comparisons) {
    for (const candidate of comparison.candidates) {
      if (candidate.workspace) owners[candidate.workspace] = comparison.name
    }
  }
  return owners
})

export const userWorkspaces = derived(
  [workspaces, candidateWorkspaces],
  ([$workspaces, $owners]) =>
    $workspaces.filter((workspace) => !Object.hasOwn($owners, workspace.id)),
)
