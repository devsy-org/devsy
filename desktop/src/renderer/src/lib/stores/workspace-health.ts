import { derived, get, writable } from "svelte/store"
import { workspaceLogLatestHooks } from "$lib/ipc/commands.js"
import type { Workspace } from "$lib/types/index.js"
import type { LatestHookFailure } from "$shared/workspace-logs.js"
import { workspaces } from "./workspaces.js"

const REFRESH_MS = 60_000
const FIRST_RETRY_MS = 5_000
const MAX_RETRIES = 10

interface Entry {
  key: string
  checkedAt: number
  failure?: LatestHookFailure
}

const entries = writable<Record<string, Entry>>({})
const pending = new Set<string>()
const retries = new Map<
  string,
  { attempt: number; timer: ReturnType<typeof setTimeout> }
>()

const latestRequest = new Map<string, symbol>()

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

function retryLater(key: string): void {
  const attempt = retries.get(key)?.attempt ?? 0
  if (attempt >= MAX_RETRIES) return
  clearTimeout(retries.get(key)?.timer)
  const delay = Math.min(FIRST_RETRY_MS * 2 ** attempt, REFRESH_MS)
  const timer = setTimeout(() => {
    const current = get(workspaces).find((item) => keyOf(item) === key)
    if (current) void checkWorkspaceHealth(current, Date.now() + REFRESH_MS)
  }, delay)
  retries.set(key, { attempt: attempt + 1, timer })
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
  const request = Symbol(key)
  latestRequest.set(workspace.id, request)
  const before = known
  try {
    const latest = await workspaceLogLatestHooks({
      context: workspace.context ?? "default",
      workspaceId: workspace.id,
      workspaceUid: workspace.uid,
    })
    if (!latest || latestRequest.get(workspace.id) !== request) return
    if (get(entries)[workspace.id] !== before) return
    recordHookFailure(workspace, latest.failure)
    if (latest.settled) retries.delete(key)
    else retryLater(key)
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
      const checked =
        entry?.key === keyOf(workspace) ? entry.failure : undefined
      const failure = checked ?? workspace.setupFailure
      if (failure && isRunning(workspace)) failures[workspace.id] = failure
    }
    return failures
  },
)

export function resetWorkspaceHealth(): void {
  entries.set({})
  pending.clear()
  latestRequest.clear()
  for (const retry of retries.values()) clearTimeout(retry.timer)
  retries.clear()
}
