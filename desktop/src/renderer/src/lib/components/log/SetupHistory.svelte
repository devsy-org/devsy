<script lang="ts">
import { ArrowLeft, ChevronRight, RefreshCw } from "@lucide/svelte"
import { onMount, tick } from "svelte"
import LoadError from "$lib/components/LoadError.svelte"
import WorkspaceRunLogs from "$lib/components/log/WorkspaceRunLogs.svelte"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { workspaceLogRuns } from "$lib/ipc/commands.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import type { LogRunSummary } from "$shared/workspace-logs.js"

let { context }: { context: string } = $props()
let runs = $state.raw<LogRunSummary[]>([])
let selected = $state.raw<LogRunSummary>()
let cursor = $state<string>()
let query = $state("")
let failed = $state(false)
let incomplete = $state(false)
let loading = $state(false)
let error = $state("")
let retryAfter = $state<string>()
let back = $state<HTMLButtonElement | HTMLAnchorElement | null>(null)
let list = $state<HTMLUListElement>()
let matches = $derived.by(() => {
  const term = query.trim().toLowerCase()
  if (!term && !failed && !incomplete) return runs
  return runs.filter(
    (run) =>
      (!failed || run.commandState === "failed") &&
      (!incomplete ||
        run.captureState === "partial" ||
        run.captureState === "unavailable") &&
      (!term ||
        run.workspaceIdAtStart?.toLowerCase().includes(term) ||
        run.runId.toLowerCase().includes(term) ||
        run.command.toLowerCase().includes(term)),
  )
})

async function load(after?: string) {
  if (loading) return
  loading = true
  error = ""
  retryAfter = after
  try {
    const page = await workspaceLogRuns({ context, after, limit: 25 })
    if (!page) throw new Error("The request was cancelled.")
    if (page.hasMore && (!page.nextCursor || page.nextCursor === after))
      throw new Error("The CLI did not return a new page of runs.")
    if (after) {
      const known = new Set(runs.map((run) => run.runId))
      runs = runs.concat(page.runs.filter((run) => !known.has(run.runId)))
    } else {
      runs = page.runs
    }
    cursor = page.hasMore ? page.nextCursor : undefined
  } catch (err) {
    error = extractErrorMessage(err)
  } finally {
    loading = false
  }
}

async function openRun(run: LogRunSummary) {
  selected = run
  await tick()
  back?.focus()
}

async function showRuns() {
  const id = selected?.runId
  selected = undefined
  await tick()
  list?.querySelector<HTMLButtonElement>(`[data-run="${id}"]`)?.focus()
}

onMount(() => {
  void load()
})
</script>

<div class="mx-auto w-full max-w-5xl space-y-5">
  <div class="space-y-2">
    {#if selected}
      <Button bind:ref={back} size="sm" variant="ghost" onclick={showRuns}><ArrowLeft /> Back to runs</Button>
    {:else}
      <Button size="sm" variant="ghost" href="#/workspaces"><ArrowLeft /> Workspaces</Button>
    {/if}
    <div class="flex items-center justify-between gap-2">
      <h1 class="text-2xl font-bold">Setup history</h1>
      {#if !selected}
        <Button variant="outline" disabled={loading} onclick={() => load()}><RefreshCw /> Refresh</Button>
      {/if}
    </div>
    <p class="text-sm text-muted-foreground">Build and lifecycle output saved in <strong>{context}</strong>, including removed workspaces.</p>
  </div>
  {#if selected}
    <p class="flex flex-wrap items-baseline gap-2">
      <span class="font-semibold break-all">{selected.workspaceIdAtStart || "Unnamed workspace"}</span>
      <code class="select-text text-xs text-muted-foreground">{selected.runId}</code>
    </p>
    <WorkspaceRunLogs {context} readOnly indexedRun={selected} />
  {:else}
    {#if runs.length}
      <div class="flex flex-wrap gap-2">
        <Input type="search" bind:value={query} class="min-w-48 flex-1" aria-label="Search setup history" placeholder="Search loaded runs by workspace, command or run ID" />
        <Button variant={failed ? "secondary" : "outline"} aria-pressed={failed} onclick={() => (failed = !failed)}>Failed commands</Button>
        <Button variant={incomplete ? "secondary" : "outline"} aria-pressed={incomplete} onclick={() => (incomplete = !incomplete)}>Incomplete output</Button>
      </div>
    {/if}
    {#if matches.length}
      <ul bind:this={list} class="divide-y rounded-lg border" aria-label="Retained runs">
        {#each matches as run (run.runId)}
          <li>
            <button type="button" data-run={run.runId} class="flex w-full items-center gap-3 rounded-md px-4 py-3 text-left text-sm hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none" onclick={() => openRun(run)}>
              <span class="min-w-0 flex-1 space-y-1">
                <span class="block truncate font-medium">{run.workspaceIdAtStart || "Unnamed workspace"}</span>
                <span class="block text-xs text-muted-foreground">{run.command} · {formatTimestamp(run.createdAt)} · <code title={run.runId}>{run.runId.slice(0, 8)}</code></span>
              </span>
              <span class="flex flex-col items-end gap-1">
                <span class={badgeVariants({ variant: run.commandState === "failed" ? "destructive" : "secondary" })}>{run.commandState}</span>
                {#if run.captureState !== "complete"}<span class="text-xs text-muted-foreground">Capture {run.captureState}</span>{/if}
              </span>
              <ChevronRight class="size-4 text-muted-foreground" />
            </button>
          </li>
        {/each}
      </ul>
    {:else if runs.length}
      <p role="status" class="text-sm text-muted-foreground">No loaded runs match these filters.{#if cursor} Load older runs to search further back.{/if}</p>
    {:else if !loading && !error}
      <p role="status" class="rounded-lg border border-dashed p-8 text-center text-sm text-muted-foreground">{#if cursor}No runs loaded. Load older runs to search further back.{:else}No retained setup runs in this context.{/if}</p>
    {/if}
    {#if error}
      <LoadError title={retryAfter ? "Could not load older runs" : "Could not refresh setup history"} message={error} onRetry={() => load(retryAfter)} />
    {:else if loading}
      <p role="status" class="text-sm text-muted-foreground">Loading setup history…</p>
    {:else if cursor}
      <Button variant="outline" onclick={() => load(cursor)}>Load older runs</Button>
    {/if}
  {/if}
</div>
