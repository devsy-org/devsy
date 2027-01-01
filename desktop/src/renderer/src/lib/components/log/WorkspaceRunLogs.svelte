<script lang="ts">
import {
  Ban,
  Check,
  Circle,
  Copy,
  Download,
  Loader2,
  Minus,
  X,
} from "@lucide/svelte"
import { onDestroy, untrack } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import LogTable from "$lib/components/log/LogTable.svelte"
import {
  workspaceLogRunCancel,
  workspaceLogRunExport,
  workspaceLogRunRead,
  workspaceLogRuns,
} from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import {
  RunReader,
  type RunReaderState,
  resolveFocus,
} from "$lib/utils/workspace-run-reader.js"
import {
  captureNotes,
  failedInvocations,
  InvocationTable,
  type InvocationView,
  invocationDetail,
  invocationStateLabel,
  invocationTitle,
  type LogRunSummary,
  type LogStream,
  outputPresence,
  TranscriptBuilder,
  transcriptText,
} from "$shared/workspace-logs.js"

let {
  context,
  workspaceId = undefined,
  workspaceUid = undefined,
  pinnedRunId = undefined,
  indexedRun = undefined,
  pinnedInvocationId = undefined,
  operationRunId = undefined,
  readOnly = false,
}: {
  context: string
  workspaceId?: string
  /** Owner UID of the live workspace. Runs with a different UID are not listed. */
  workspaceUid?: string
  pinnedRunId?: string
  indexedRun?: LogRunSummary
  pinnedInvocationId?: string
  /** Run of the operation in progress. It never replaces an explicit choice. */
  operationRunId?: string
  /** Known-run view: stored identity only, no live workspace binding. */
  readOnly?: boolean
} = $props()

let runs = $state<LogRunSummary[]>([])
let runsError = $state<string | undefined>()
let runsLoaded = $state(false)
let selectedRunId = $state<string | undefined>()
let userSelected = $state(false)
let selectedInvocation = $state<string | undefined>()
let exporting = $state(false)
let query = $state("")
let streamFilter = $state<LogStream | "all">("all")
let searchInput = $state<HTMLInputElement | null>(null)
let reader = $state<RunReaderState>({
  records: [],
  complete: false,
  loading: false,
  viewTruncated: false,
})

const runReader = new RunReader({
  read: workspaceLogRunRead,
  onChange: (next) => {
    reader = next
  },
})
let runsGeneration = 0

let liveWorkspaceId = $derived(readOnly ? undefined : workspaceId)
let liveWorkspaceUid = $derived(readOnly ? undefined : workspaceUid)

async function loadRuns() {
  const generation = ++runsGeneration
  try {
    const res = await workspaceLogRuns({
      context,
      workspaceId: liveWorkspaceId,
      workspaceUid: liveWorkspaceUid,
    })
    if (generation !== runsGeneration || !res) return
    runs = res.runs
    runsError = undefined
  } catch (error) {
    if (generation !== runsGeneration) return
    runsError = extractErrorMessage(error)
  } finally {
    if (generation === runsGeneration) runsLoaded = true
  }
}

$effect(() => {
  void context
  void liveWorkspaceId
  void liveWorkspaceUid
  void operationRunId
  if (indexedRun) {
    runs = [{ ...indexedRun }]
    runsLoaded = true
    return
  }
  runsLoaded = false
  void loadRuns()
})

$effect(() => {
  const live = reader.run
  if (!live) return
  untrack(() => {
    const index = runs.findIndex((run) => run.runId === live.runId)
    if (index >= 0 && runs[index].commandState !== live.commandState) {
      runs[index] = { ...runs[index], commandState: live.commandState }
    }
  })
})

// A deep link wins on entry, then the latest run. An explicit pick is kept.
$effect(() => {
  if (userSelected && selectedRunId) return
  selectedRunId = indexedRun?.runId ?? pinnedRunId ?? runs[0]?.runId
})

$effect(() => {
  void selectedRunId
  clearFilters()
})

$effect(() => {
  const runId = selectedRunId
  if (!runId) {
    runReader.stop()
    reader = {
      records: [],
      complete: false,
      loading: false,
      viewTruncated: false,
    }
    return
  }
  runReader.start({
    context,
    runId,
    workspaceId: liveWorkspaceId,
    workspaceUid: liveWorkspaceUid,
  })
})

onDestroy(() => {
  runReader.stop()
  // Only history readers: the workspace task follower must keep running.
  void workspaceLogRunCancel().catch(() => undefined)
})

let views = $derived.by(() => {
  const table = new InvocationTable()
  table.apply(reader.records)
  table.markUnavailable(
    (reader.availability ?? [])
      .filter((a) => !a.available)
      .map((a) => a.producerId),
  )
  table.markSettled(reader.complete)
  return table.list()
})

// Wait for the first page so a missing step is not reported while loading.
let focus = $derived(
  reader.run && !reader.loading
    ? resolveFocus(
        views,
        selectedRunId === pinnedRunId ? pinnedInvocationId : undefined,
        selectedInvocation,
        selectedRunId === pinnedRunId && !!pinnedRunId,
      )
    : { mode: "all" as const },
)

let shownIds = $derived.by(() => {
  if (focus.mode === "invocation") return new Set([focus.id])
  if (focus.mode === "failed")
    return new Set(failedInvocations(views).map((v) => v.id))
  return undefined
})

let transcript = $derived.by(() => {
  const titles = new Map(views.map((v) => [v.id, invocationTitle(v)]))
  const builder = new TranscriptBuilder((id) => titles.get(id) ?? "")
  builder.append(
    shownIds
      ? reader.records.filter(
          (r) => r.invocationId && shownIds.has(r.invocationId),
        )
      : reader.records,
  )
  return builder.snapshot()
})

let pattern = $derived(
  query
    ? new RegExp(query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "iu")
    : undefined,
)
let filtering = $derived(pattern !== undefined || streamFilter !== "all")
let matches = $derived(
  filtering
    ? transcript.filter(
        (line) =>
          (streamFilter === "all" || line.stream === streamFilter) &&
          (!pattern || pattern.test(line.text)),
      )
    : transcript,
)
let hasCombined = $derived(
  streamFilter === "combined" ||
    transcript.some((line) => line.stream === "combined"),
)

let notes = $derived(
  reader.run
    ? captureNotes(reader.run, reader.availability, reader.complete)
    : [],
)

let focusView = $derived(
  focus.mode === "invocation"
    ? views.find((v) => v.id === focus.id)
    : undefined,
)

let output = $state<HTMLDivElement>()
let revealed: string | undefined

$effect(() => {
  if (!pinnedInvocationId || selectedRunId !== pinnedRunId) return
  if (focus.mode !== "invocation" || focus.id !== pinnedInvocationId) return
  if (!output || transcript.length === 0 || revealed === focus.id) return
  revealed = focus.id
  setTimeout(() => output?.scrollIntoView?.({ block: "nearest" }), 150)
})

function presenceMessage(view: InvocationView): string | undefined {
  const presence = outputPresence(view)
  if (presence === "empty")
    return "Completed with no output (captured, 0 bytes)."
  if (presence === "not-captured")
    return "Output was not captured for this step."
  if (view.state === "skipped")
    return invocationDetail(view) || "This step was skipped."
  return undefined
}

const STATE_ICON: Partial<Record<InvocationView["state"], typeof Check>> = {
  succeeded: Check,
  failed: X,
  running: Loader2,
  skipped: Minus,
  canceled: Ban,
}

function stateTone(state: InvocationView["state"]) {
  if (state === "failed") return "bg-destructive/15 text-destructive"
  if (state === "succeeded")
    return "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
  if (state === "running") return "bg-primary/15 text-primary"
  return "bg-muted text-muted-foreground"
}

function runLabel(run: LogRunSummary): string {
  return `${formatTimestamp(run.createdAt)} - ${run.command} - ${run.commandState}`
}

function selectRun(event: Event) {
  userSelected = true
  selectedInvocation = undefined
  selectedRunId = (event.currentTarget as HTMLSelectElement).value
}

function clearFilters() {
  query = ""
  streamFilter = "all"
}

function resetSearch() {
  clearFilters()
  searchInput?.focus()
}

function selectStep(view: InvocationView) {
  selectedInvocation =
    selectedInvocation === view.id && focus.mode === "invocation"
      ? undefined
      : view.id
}

async function copy() {
  try {
    await navigator.clipboard.writeText(transcriptText(transcript, notes))
    toasts.success("Copied to clipboard")
  } catch {
    toasts.error("Failed to copy to clipboard")
  }
}

async function exportRun() {
  if (!selectedRunId || exporting) return
  exporting = true
  try {
    const result = await workspaceLogRunExport({
      context,
      runId: selectedRunId,
      workspaceId: liveWorkspaceId,
      workspaceUid: liveWorkspaceUid,
      invocationId: focus.mode === "invocation" ? focus.id : undefined,
    })
    if (result.status === "saved")
      toasts.success(
        result.gaps
          ? "Saved. The file notes gaps in the retained history."
          : "Saved retained output",
      )
  } catch (error) {
    toasts.error(`Export failed: ${extractErrorMessage(error)}`)
  } finally {
    exporting = false
  }
}
</script>

<section aria-label="Setup and build history" class="space-y-3" data-testid="workspace-run-logs">
  {#if runsError}
    <p class="rounded-md border p-3 text-sm text-destructive" role="alert">
      Could not read setup history: {runsError}
    </p>
  {/if}

  {#if runsLoaded && runs.length === 0 && !pinnedRunId && !runsError}
    <p class="rounded-md border p-4 text-sm text-muted-foreground">
      No retained setup history for this workspace yet. Output from builds and lifecycle hooks is kept here after the next run.
    </p>
  {:else if selectedRunId}
    <div class="flex flex-wrap items-center gap-2">
      {#if indexedRun}
        <span class="text-sm font-medium">{indexedRun.command} · {formatTimestamp(indexedRun.createdAt)}</span>
      {:else}
      <label class="text-xs text-muted-foreground" for="workspace-run-select">Run</label>
      <select
        id="workspace-run-select"
        class="min-w-0 max-w-full rounded-md border bg-background px-2 py-1 text-sm"
        value={selectedRunId}
        onchange={selectRun}
      >
        {#each runs as run (run.runId)}
          <option value={run.runId}>{runLabel(run)}</option>
        {/each}
        {#if !runs.some((run) => run.runId === selectedRunId)}
          <option value={selectedRunId}>Run {selectedRunId.slice(0, 8)}</option>
        {/if}
      </select>
      {/if}
      {#if reader.run && reader.run.commandState !== "succeeded"}
        <span class={badgeVariants({ variant: reader.run.commandState === "failed" ? "destructive" : "secondary" })}>
          Command {reader.run.commandState}
        </span>
      {/if}
      {#if reader.run && reader.run.captureState !== "complete"}
        <span class={badgeVariants({ variant: "outline" })}>Capture {reader.run.captureState}</span>
      {/if}
      {#if readOnly && reader.run}
        <span class="text-xs text-muted-foreground">
          Read-only history{reader.run.workspaceIdAtStart ? ` for ${reader.run.workspaceIdAtStart}` : ""}
        </span>
      {/if}
      <div class="ml-auto flex gap-1">
        <Button variant="ghost" size="sm" onclick={copy} disabled={transcript.length === 0}>
          <Copy class="h-4 w-4" aria-hidden="true" />
          Copy
        </Button>
        <Button variant="ghost" size="sm" onclick={exportRun} disabled={exporting}>
          <Download class="h-4 w-4" aria-hidden="true" />
          {exporting ? "Exporting..." : "Export"}
        </Button>
      </div>
    </div>

    {#if reader.error}
      <p class="rounded-md border p-3 text-sm text-destructive" role="alert">{reader.error}</p>
    {/if}

    {#each notes as note (note)}
      <p class="text-xs text-muted-foreground">{note}</p>
    {/each}

    <div class={views.length > 0 ? "grid items-start gap-3 md:grid-cols-[17rem_minmax(0,1fr)]" : ""}>
    {#if views.length > 0}
      <ul class="space-y-0.5 rounded-lg border p-1" aria-label="Build and lifecycle steps">
        {#each views as view (view.id)}
          {@const Icon = STATE_ICON[view.state] ?? Circle}
          <li>
            <button
              type="button"
              class="flex w-full items-start gap-2.5 rounded-md px-2 py-2 text-left hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none {focus.mode === 'invocation' && focus.id === view.id ? 'bg-muted' : ''}"
              aria-pressed={focus.mode === "invocation" && focus.id === view.id}
              onclick={() => selectStep(view)}
            >
              <span class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full {stateTone(view.state)}" aria-hidden="true">
                <Icon class="size-3 {view.state === 'running' ? 'animate-spin motion-reduce:animate-none' : ''}" />
              </span>
              <span class="min-w-0 flex-1">
                <span class="block break-words font-mono text-xs {view.state === 'skipped' ? 'text-muted-foreground' : 'font-medium'}">{invocationTitle(view)}</span>
                <span class="flex flex-wrap gap-x-2 text-xs text-muted-foreground">
                  <span class={view.state === "failed" ? "text-destructive" : ""}>{invocationStateLabel(view.state)}</span>
                  {#if invocationDetail(view)}<span>{invocationDetail(view)}</span>{/if}
                  {#if outputPresence(view) === "not-captured"}
                    <span>output not captured</span>
                  {:else if outputPresence(view) === "empty"}
                    <span>no output</span>
                  {/if}
                </span>
              </span>
            </button>
          </li>
        {/each}
      </ul>
    {/if}
    <div class="min-w-0 space-y-2">

    {#if focus.mode === "failed" && focus.fallback}
      <p class="text-xs text-muted-foreground">
        The linked step is not in this run. Showing its failed steps instead.
      </p>
    {/if}

    {#if transcript.length > 0 || filtering}
      <div class="space-y-1 px-[3px]" role="search" aria-label="Output filters">
        <div class="flex flex-wrap items-center gap-2">
          <Input
            bind:ref={searchInput}
            bind:value={query}
            type="search"
            aria-label="Search output"
            placeholder="Search output"
            maxlength={1024}
            spellcheck={false}
            class="h-8 w-auto flex-1 basis-40 text-sm"
          />
          <select
            aria-label="Stream"
            class="h-8 rounded-md border bg-background px-2 text-sm"
            bind:value={streamFilter}
          >
            <option value="all">All streams</option>
            <option value="stdout">stdout</option>
            <option value="stderr">stderr</option>
            {#if hasCombined}
              <option value="combined">out+err</option>
            {/if}
          </select>
          <Button variant="ghost" size="sm" onclick={resetSearch} disabled={!filtering}>Clear</Button>
        </div>
        <div class="flex flex-wrap justify-between gap-x-3 text-xs text-muted-foreground">
          <p role="status">
            {#if filtering && transcript.length > 0}
              Matching lines: {matches.length.toLocaleString()} of {transcript.length.toLocaleString()}
            {/if}
          </p>
          {#if filtering}
            <p>Copy and Export ignore these filters.</p>
          {/if}
        </div>
      </div>
    {/if}

    <div bind:this={output}>
    {#if focusView && presenceMessage(focusView) && transcript.length === 0}
      <p class="rounded-md border p-4 text-sm text-muted-foreground">{presenceMessage(focusView)}</p>
    {:else if transcript.length === 0}
      <p class="rounded-md border p-4 text-sm text-muted-foreground">
        {reader.loading ? "Loading..." : "No output retained for this selection."}
      </p>
    {:else if matches.length === 0}
      <p class="rounded-md border p-4 text-sm text-muted-foreground">No output matches these filters.</p>
    {:else}
      <LogTable lines={[]} transcript={matches} highlight={pattern} follow maxHeightClass="max-h-[50vh]" class="min-h-40 bg-muted/20" />
    {/if}
    </div>
    </div>
    </div>

    {#if reader.viewTruncated}
      <p class="text-xs text-muted-foreground">
        Only the first part of this run is shown{filtering ? " and searched" : ""}. Export to save everything that was retained.
      </p>
    {/if}
  {/if}
</section>
