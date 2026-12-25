import { derived, get, writable } from "svelte/store"
import { workspaceLogLatestHooks } from "$lib/ipc/commands.js"
import type { Workspace } from "$lib/types/index.js"
import type { LatestHookFailure } from "$shared/workspace-logs.js"
import { workspaces } from "./workspaces.js"

const REFRESH_MS = 60_000

interface Entry {
  key: string
  checkedAt: number
  failure?: LatestHookFailure
}

const entries = writable<Record<string, Entry>>({})
const pending = new Set<string>()

function keyOf(workspace: Workspace): string {
  return `${workspace.context ?? "default"}|${workspace.id}|${workspace.uid ?? ""}`
}

function isRunning(workspace: Workspace): boolean {
  return workspace.status?.toLowerCase() === "running"
}

export function recordHookFailure(
  workspace: Pick<Workspace, "id" | "context" | "uid">,
  failure: LatestHookFailure | undefined,
): void {
  const key = keyOf(workspace as Workspace)
  entries.update((all) => ({
    ...all,
    [workspace.id]: { key, checkedAt: Date.now(), failure },
  }))
}

export async function checkWorkspaceHealth(
  workspace: Workspace,
  now = Date.now(),
): Promise<void> {
  if (!isRunning(workspace)) return
  const key = keyOf(workspace)
  const known = get(entries)[workspace.id]
  if (known?.key === key && now - known.checkedAt < REFRESH_MS) return
  if (pending.has(key)) return
  pending.add(key)
  try {
    const latest = await workspaceLogLatestHooks({
      context: workspace.context ?? "default",
      workspaceId: workspace.id,
      workspaceUid: workspace.uid,
    })
    if (latest) recordHookFailure(workspace, latest.failure)
  } catch {
    return
  } finally {
    pending.delete(key)
  }
}

export const setupFailures = derived(
  [entries, workspaces],
  ([$entries, $workspaces]) => {
    const failures: Record<string, LatestHookFailure> = {}
    for (const workspace of $workspaces) {
      const entry = $entries[workspace.id]
      if (
        entry?.failure &&
        entry.key === keyOf(workspace) &&
        isRunning(workspace)
      )
        failures[workspace.id] = entry.failure
    }
    return failures
  },
)

export function resetWorkspaceHealth(): void {
  entries.set({})
  pending.clear()
}
