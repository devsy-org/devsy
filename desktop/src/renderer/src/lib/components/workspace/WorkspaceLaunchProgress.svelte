<script lang="ts">
import {
  Check,
  Clock3,
  ExternalLink,
  Loader2,
  Minus,
  Terminal,
  X,
} from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import ErrorSummary from "$lib/components/ErrorSummary.svelte"
import type { FriendlyError } from "$shared/friendly-error.js"
import { humanPhase } from "$shared/workspace-operation.js"
import type { WorkspaceLaunchTimeline } from "$lib/utils/workspace-launch-timeline.js"
import type { LaunchConfirmationState } from "$lib/utils/workspace-launch-presentation.js"
import {
  presentLaunchOperation,
  topLevelLaunchOperations,
} from "$lib/utils/workspace-launch-presentation.js"

interface Props {
  workspaceId: string
  label?: string
  provider?: string
  ideLabel?: string
  timeline: WorkspaceLaunchTimeline
  running: boolean
  error?: string
  friendly?: FriendlyError
  hint?: string
  confirmationState: LaunchConfirmationState
  logError?: string
  refreshError?: string
  refreshRetrying?: boolean
  onRetryStatus?: () => void
  elapsedMs: number
  logsAvailable: boolean
  logsOpen: boolean
  onToggleLogs: () => void
  /** Set when the run recorded retained output, even for successful hooks. */
  onViewOutput?: () => void
  latestLine?: string
}

let {
  workspaceId,
  label,
  provider,
  ideLabel,
  timeline,
  running,
  error,
  friendly,
  hint,
  confirmationState,
  logError,
  refreshError,
  refreshRetrying = false,
  onRetryStatus,
  elapsedMs,
  logsAvailable,
  logsOpen,
  onToggleLogs,
  onViewOutput,
  latestLine,
}: Props = $props()

const visibleOperations = $derived(topLevelLaunchOperations(timeline))
const operationRows = $derived.by(() => {
  if (friendly) {
    return visibleOperations.map((operation) => ({
      operation,
      presentation: {
        ...presentLaunchOperation(operation, timeline, error),
        errorMessage: undefined,
      },
    }))
  }
  const shownErrors = new Set<string>()
  return visibleOperations.map((operation) => {
    const presentation = presentLaunchOperation(operation, timeline, error)
    const hasFailure =
      operation.state === "failed" || presentation.hasFailedDescendant
    if (
      hasFailure &&
      presentation.errorMessage &&
      shownErrors.has(presentation.errorMessage)
    ) {
      return {
        operation,
        presentation: { ...presentation, errorMessage: undefined },
      }
    }
    if (hasFailure && presentation.errorMessage) {
      shownErrors.add(presentation.errorMessage)
    }
    return { operation, presentation }
  })
})
const visibleFailure = $derived(
  operationRows.some(
    ({ operation, presentation }) =>
      operation.state === "failed" || presentation.hasFailedDescendant,
  ),
)

const headline = $derived(
  confirmationState === "confirmed"
    ? "Workspace ready"
    : confirmationState === "confirming"
      ? "Confirming workspace status"
      : confirmationState === "stale"
        ? "Workspace created"
        : confirmationState === "failed"
          ? "Workspace creation failed"
          : "Launching workspace",
)

const busy = $derived(running || confirmationState === "confirming")
const failedHeadline = $derived(confirmationState === "failed")
const stepRunning = $derived(
  operationRows.some(({ operation }) => operation.state === "running"),
)
const waiting = $derived(
  running && !stepRunning && !visibleFailure && operationRows.length > 0,
)

function duration(value?: number): string | undefined {
  if (value === undefined) return undefined
  return `${(value / 1000).toFixed(1)}s`
}

function elapsed(value: number): string {
  const seconds = Math.floor(value / 1000)
  const minutes = Math.floor(seconds / 60)
  return `${minutes}:${String(seconds % 60).padStart(2, "0")}`
}
</script>

<section class="space-y-4" aria-busy={running || refreshRetrying} aria-label="Workspace launch activity">
  <header class="flex items-start gap-3 pr-8">
    <span
      class="flex size-10 shrink-0 items-center justify-center rounded-full {failedHeadline ? 'bg-destructive/15 text-destructive' : confirmationState === 'confirmed' ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400' : 'bg-primary/15 text-primary'}"
      aria-hidden="true"
    >
      {#if failedHeadline}
        <X class="size-5" />
      {:else if busy}
        <Loader2 class="size-5 animate-spin motion-reduce:animate-none" />
      {:else}
        <Check class="size-5" />
      {/if}
    </span>
    <div class="min-w-0 flex-1 space-y-1">
      <h2
        class="text-lg font-semibold leading-6 tracking-tight"
        aria-live={confirmationState === "confirming" ? "polite" : undefined}
      >
        {headline}
      </h2>
      <div class="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-sm">
        <span class="break-all font-medium">{label ?? workspaceId}</span>
        {#if label}<span class="break-all font-mono text-xs text-muted-foreground">{workspaceId}</span>{/if}
        {#if provider}<span class="break-all text-muted-foreground">{provider}</span>{/if}
        {#if ideLabel}<span class="break-all text-muted-foreground">{ideLabel}</span>{/if}
      </div>
    </div>
    <span class="inline-flex items-center gap-1.5 pt-1 text-sm text-muted-foreground">
      <Clock3 class="size-4" aria-hidden="true" />
      <span class="sr-only">Elapsed</span>
      <span class="tabular-nums">{elapsed(elapsedMs)}</span>
    </span>
  </header>

  {#if logError}
    <p role="status" class="text-sm font-medium text-amber-700 dark:text-amber-400">{logError}</p>
  {/if}
  {#if confirmationState === "stale" && refreshError}
    <div class="space-y-2" role="status" aria-live="polite">
      <p class="text-sm font-medium text-amber-700 dark:text-amber-400">Status may be out of date</p>
        <Button
          variant="outline"
          size="sm"
          disabled={refreshRetrying}
          onclick={onRetryStatus}
        >
          {refreshRetrying ? "Retrying status…" : "Retry status"}
        </Button>
    </div>
  {/if}

  <div class="space-y-2">
    {#if operationRows.length}
      <ol class="rounded-lg border py-1" aria-label="Workspace lifecycle">
        {#each operationRows as row (row.operation.key)}
          {@const operation = row.operation}
          {@const presentation = row.presentation}
          <li class="relative flex gap-3 px-4 py-2 not-last:before:absolute not-last:before:top-8 not-last:before:-bottom-2 not-last:before:left-[1.75rem] not-last:before:w-px not-last:before:bg-border {operation.state === 'running' ? 'bg-primary/5' : ''}">
            <span class="z-10 flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-muted" aria-hidden="true">
              {#if operation.state === "running"}
                <Loader2 class="h-4 w-4 animate-spin text-primary motion-reduce:animate-none" />
              {:else if operation.state === "succeeded"}
                <Check class="h-4 w-4 text-muted-foreground" />
              {:else if operation.state === "failed"}
                <X class="h-4 w-4 text-destructive" />
              {:else}
                <Minus class="h-4 w-4 text-muted-foreground" />
              {/if}
            </span>
            <div class="min-w-0 flex-1">
              <div class="flex items-baseline justify-between gap-3">
                <span
                  class="break-words text-sm font-medium leading-6"
                  class:text-destructive={operation.state === "failed"}
                  aria-live={operation.state === "running" ? "polite" : undefined}
                >
                  {#if operation.state === "failed"}Failed: {:else if operation.state === "skipped"}Skipped: {/if}
                  {humanPhase(operation.phase) ?? operation.phase}
                </span>
                {#if duration(operation.durationMs)}
                  <span class="shrink-0 text-xs tabular-nums text-muted-foreground">{duration(operation.durationMs)}</span>
                {/if}
              </div>
              {#if operation.state === "running" && latestLine}
                <p class="truncate font-mono text-xs text-muted-foreground" title={latestLine}>{latestLine}</p>
              {/if}
              {#if onViewOutput && operation.phase === "running_lifecycle_hook" && operation.state !== "running"}
                <button
                  type="button"
                  class="mt-1 text-xs text-primary underline-offset-2 hover:underline"
                  aria-label="View output for {humanPhase(operation.phase) ?? operation.phase}"
                  onclick={onViewOutput}
                >View output</button>
              {/if}
              {#if presentation.descendants.length}
                <div class="mt-2 space-y-1.5 border-l border-border pl-3">
                  {#each presentation.descendants as descendant (descendant.operation.key)}
                    {@const child = descendant.operation}
                    <p
                      class="break-words text-xs leading-5 {child.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}"
                      style:margin-left="{Math.min(descendant.depth - 1, 4) * 0.75}rem"
                      aria-live={child.state === "running" ? "polite" : undefined}
                    >
                      {#if child.state === "failed"}Failed: {:else if child.state === "skipped"}Skipped: {:else if child.state === "succeeded"}Completed: {/if}
                      {humanPhase(child.phase) ?? child.phase}{child.step ? `: ${child.step}` : child.state === "running" ? "…" : ""}
                    </p>
                    {#if child.state === "failed" && child.key === presentation.detail?.key && presentation.errorMessage}
                      <p class="break-words text-sm text-destructive" aria-live="assertive">{presentation.errorMessage}</p>
                    {/if}
                  {/each}
                </div>
              {/if}
              {#if operation.state === "failed" && !presentation.hasFailedDescendant && presentation.errorMessage}
                <p class="break-words text-sm text-destructive" aria-live="assertive">{presentation.errorMessage}</p>
              {/if}
              {#if operation.state === "skipped" && operation.step}
                <p class="text-sm text-muted-foreground">{operation.step}</p>
              {/if}
            </div>
          </li>
        {/each}
        {#if waiting}
          <li class="flex gap-3 bg-primary/5 px-4 py-2">
            <span class="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-muted" aria-hidden="true">
              <Loader2 class="h-4 w-4 animate-spin text-primary motion-reduce:animate-none" />
            </span>
            <div class="min-w-0 flex-1">
              <span class="text-sm font-medium leading-6">Continuing setup…</span>
              {#if latestLine}
                <p class="truncate font-mono text-xs text-muted-foreground" title={latestLine}>{latestLine}</p>
              {/if}
            </div>
          </li>
        {/if}
      </ol>
    {:else if error && !friendly}
      <p class="break-words text-sm text-destructive" aria-live="assertive">{error}</p>
    {:else if running}
      <p class="text-sm text-muted-foreground" aria-live="polite">Launching workspace {label ?? workspaceId}…</p>
    {/if}
  </div>

  {#if friendly}
    <div role="alert"><ErrorSummary error={friendly} /></div>
  {:else if error && !visibleFailure && visibleOperations.length > 0}
    <p class="break-words text-sm text-destructive" aria-live="assertive">{error}</p>
  {/if}
  {#if !friendly && hint && visibleFailure}
    <p class="break-words text-sm">{hint}</p>
  {/if}

  {#if logsAvailable || onViewOutput}
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        {#if logsAvailable}
          <Button variant="outline" size="sm" aria-expanded={logsOpen} onclick={onToggleLogs}>
            <Terminal class="h-4 w-4" aria-hidden="true" />
            {logsOpen ? "Hide logs" : "View logs"}
          </Button>
        {/if}
      </div>
      {#if onViewOutput}
        <Button variant="ghost" size="sm" class="text-muted-foreground" onclick={onViewOutput}>
          <ExternalLink class="h-4 w-4" aria-hidden="true" />
          View setup output
        </Button>
      {/if}
    </div>
  {/if}
</section>
