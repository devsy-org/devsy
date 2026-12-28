<script lang="ts">
import { workspaceJobs } from "$lib/stores/workspaces.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { workspaceRefresh } from "$lib/ipc/commands.js"
import { Loader2 } from "@lucide/svelte"
import {
  LAST_START_FAILED,
  presentWorkspaceStatus,
  type WorkspaceJob,
} from "$shared/workspace-operation.js"
import { goto } from "$lib/router.js"
import { activeContext } from "$lib/stores/contexts.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import ErrorSummary from "$lib/components/ErrorSummary.svelte"
import { type ErrorFailure, friendlyError } from "$shared/friendly-error.js"

let {
  id,
  status,
  statusError,
  job: jobOverride,
  density = "compact",
  lastFailure,
  onViewLogs,
}: {
  id: string
  status?: string
  statusError?: string
  job?: WorkspaceJob
  density?: "compact" | "expanded"
  lastFailure?: ErrorFailure
  onViewLogs?: () => void
} = $props()
let job = $derived(jobOverride ?? $workspaceJobs[id])
let view = $derived(presentWorkspaceStatus({ lifecycle: status, job }))
let statusUnavailable = $derived(
  statusError && (!job || job.state === "succeeded"),
)
let foundLater = $derived(view.error === LAST_START_FAILED)
let friendly = $derived(
  view.error
    ? friendlyError(foundLater ? lastFailure : job?.failure)
    : undefined,
)
let error = $derived(
  foundLater && lastFailure
    ? `The last start failed: ${lastFailure.message}`
    : view.error,
)
let refreshing = $state(false)
function viewLogs(event: MouseEvent) {
  event.stopPropagation()
  if (onViewLogs) onViewLogs()
  else if (job?.runId)
    goto(
      workspaceLogsRoute(id, {
        context: $activeContext || "default",
        runId: job.runId,
        invocationId: job.failedInvocationId,
      }),
    )
  else goto(`/workspaces/${id}?tab=logs`)
}
async function retryRefresh(event: MouseEvent) {
  event.stopPropagation()
  refreshing = true
  try {
    await workspaceRefresh(id)
  } catch (error) {
    toasts.error(
      `Could not refresh workspace status: ${extractErrorMessage(error)}`,
    )
  } finally {
    refreshing = false
  }
}
const badgeVariant = $derived(
  view.tone === "warning"
    ? "secondary"
    : (view.tone as "default" | "secondary" | "outline" | "destructive"),
)
</script>

<div
  role="status"
  aria-live={view.error ? "assertive" : "polite"}
  aria-busy={view.busy}
  class={density === "compact" ? "flex items-center" : "flex min-h-10 flex-col items-start gap-1"}
>
  <span
    class={badgeVariants({ variant: statusUnavailable ? "secondary" : badgeVariant })}
    title={statusUnavailable ? statusError : undefined}
  >
    {#if view.busy}<Loader2 class="size-3 animate-spin" aria-hidden="true" />{/if}
    {#if statusUnavailable}
      {status ? `Last known: ${view.headline}` : "Status unavailable"}
    {:else}
      {view.headline}
    {/if}
  </span>
  {#if density === "expanded" && (view.error || view.recovery || view.phase)}
    <span
      data-slot="workspace-operation-detail"
      class="max-w-full whitespace-normal text-sm leading-6 [overflow-wrap:anywhere] {view.error
        ? 'text-destructive'
        : view.recovery
          ? 'text-amber-700 dark:text-amber-400'
          : 'text-muted-foreground'}"
      title={friendly ? undefined : (error ?? view.recovery?.message ?? view.phase ?? undefined)}
    >
      {#if view.error}
        {#if friendly}<ErrorSummary error={friendly} />{:else}<span class="line-clamp-3">{error}</span>{/if}<button
          type="button"
          class="font-medium text-foreground underline underline-offset-2"
          aria-label="View logs for {id}"
          onclick={viewLogs}>View logs</button
        >
      {:else if view.recovery}
        &#9888; {view.recovery.message}{#if view.recovery.canRetry}{" "}<button
            type="button"
            class="font-medium text-foreground underline underline-offset-2"
            aria-label="Retry status for {id}"
            disabled={refreshing}
            onclick={retryRefresh}>Retry</button
          >{/if}
      {:else if view.phase}
        {view.phase}
      {/if}
    </span>
  {/if}
  {#if density === "expanded" && view.error && job?.logError}
    <p class="text-sm text-amber-700 dark:text-amber-400">{job.logError}</p>
  {/if}
</div>
