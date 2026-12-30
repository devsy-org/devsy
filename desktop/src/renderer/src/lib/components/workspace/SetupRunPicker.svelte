<script module lang="ts">
export interface SetupRunSelection {
  selectedRunId(scope: string): string | undefined
}
</script>

<script lang="ts">
import { onMount, untrack } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { workspaceLogRuns } from "$lib/ipc/commands.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import type { LogRunSummary } from "$shared/workspace-logs.js"

let { setupScope, context, workspaceId, workspaceUid }: {
  setupScope: string
  context: string
  workspaceId: string
  workspaceUid: string
} = $props()

const id = $props.id()
const openedScope = untrack(() => setupScope)
let runs = $state.raw<LogRunSummary[]>([])
let cursor = $state<string>()
let loading = $state(true)
let error = $state("")
let chosen = $state("")
let run = $derived(runs.find((entry) => entry.runId === chosen))

export function selectedRunId(scope: string): string | undefined {
  return scope === openedScope && !loading && !error ? run?.runId : undefined
}

async function load(after?: string) {
  loading = true
  error = ""
  try {
    const page = await workspaceLogRuns({ context, workspaceId, workspaceUid, after })
    if (!page) throw new Error("The history request was canceled.")
    const startup = page.runs.filter((entry) =>
      entry.command === "up" && entry.context === context && entry.workspaceUid === workspaceUid,
    )
    runs = after ? [...runs, ...startup.filter((entry) => !runs.some((old) => old.runId === entry.runId))] : startup
    cursor = page.hasMore ? page.nextCursor : undefined
    if (!after) chosen = ""
  } catch (failure) {
    error = extractErrorMessage(failure)
  } finally {
    loading = false
  }
}

onMount(() => { void load() })
</script>

<div class="space-y-2 rounded-md border p-3">
  <p id="{id}-help" class="text-xs text-muted-foreground">
    Devsy checks this exact run, including deferred hooks, before starting the task. A running workspace or a successful start command alone does not mean setup passed.
  </p>
  {#if loading}
    <p class="text-xs text-muted-foreground" role="status">Loading retained setup runs…</p>
  {:else if error}
    <p class="text-xs text-destructive [overflow-wrap:anywhere]" role="alert">Could not load retained setup runs: {error}</p>
  {:else if runs.length === 0}
    <p class="text-xs text-muted-foreground" role="status">{cursor ? "No workspace starts on this page." : "No retained setup runs for this workspace."}</p>
  {/if}
  {#if runs.length > 0}
    <label class="block min-w-0 space-y-1">
      <span class="text-sm">Retained setup run</span>
      <select bind:value={chosen} disabled={loading || !!error} aria-describedby="{id}-help" class="block w-full min-w-0 rounded-md border bg-background px-2 py-1.5 text-sm focus-visible:ring-2 focus-visible:ring-ring">
        <option value="">Choose a run</option>
        {#each runs as entry (entry.runId)}
          <option value={entry.runId}>{formatTimestamp(entry.createdAt)} · {entry.commandState} · {entry.runId.slice(0, 8)}</option>
        {/each}
      </select>
    </label>
    {#if run}
      <dl class="space-y-1 text-xs text-muted-foreground" aria-label="Recorded setup run">
        <div class="flex flex-wrap gap-x-2"><dt>Run ID</dt><dd class="min-w-0 font-mono [overflow-wrap:anywhere]">{run.runId}</dd></div>
        <div class="flex flex-wrap gap-x-2"><dt>Recorded</dt><dd>{formatTimestamp(run.createdAt)}</dd></div>
        <div class="flex flex-wrap gap-x-2"><dt>Start command</dt><dd>{run.commandState}</dd></div>
        <div class="flex flex-wrap gap-x-2"><dt>Output capture</dt><dd>{run.captureState}{run.conditions?.length ? ` (${run.conditions.map((condition) => condition.replaceAll("_", " ")).join(", ")})` : ""}</dd></div>
      </dl>
    {/if}
  {/if}
  {#if !loading}
    <div class="flex flex-wrap gap-1">
      {#if cursor && !error}
        <Button type="button" size="sm" variant="ghost" onclick={() => load(cursor)}>Load older runs</Button>
      {/if}
      <Button type="button" size="sm" variant="ghost" onclick={() => load()}>{error ? "Retry history" : "Refresh history"}</Button>
    </div>
  {/if}
</div>
