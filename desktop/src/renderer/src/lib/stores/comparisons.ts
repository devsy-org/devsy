import { derived, writable } from "svelte/store"
import { compareList } from "$lib/ipc/commands.js"
import type { Comparison } from "$shared/compare.js"
import { workspaces } from "./workspaces.js"

const REFRESH_MS = 5_000

export const comparisons = writable<Comparison[]>([])

let timer: ReturnType<typeof setInterval> | undefined

export async function refreshComparisons(): Promise<void> {
  try {
    comparisons.set(await compareList())
  } catch {
    return
  }
}

export function initComparisons(): void {
  void refreshComparisons()
  clearInterval(timer)
  timer = setInterval(() => void refreshComparisons(), REFRESH_MS)
}

export function destroyComparisons(): void {
  clearInterval(timer)
  timer = undefined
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
