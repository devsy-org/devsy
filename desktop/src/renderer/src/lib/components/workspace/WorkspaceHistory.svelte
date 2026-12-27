<script lang="ts">
import { CircleCheck, CircleX, LoaderCircle } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { workspaceLogRuns } from "$lib/ipc/commands.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import type { CommandState, LogRunSummary } from "$shared/workspace-logs.js"

let {
  context,
  workspaceId,
  workspaceUid = undefined,
  operationRunId = undefined,
  operationState = undefined,
}: {
  operationState?: string
  context: string
  workspaceId: string
  workspaceUid?: string
  operationRunId?: string
} = $props()

const COMMANDS: Record<string, string> = {
  up: "Start",
  stop: "Stop",
  delete: "Delete",
  build: "Build",
  rebuild: "Rebuild",
  reset: "Reset",
}
const STATES: Partial<Record<CommandState, string>> = {
  pending: "Waiting",
  running: "In progress",
  succeeded: "Finished",
  failed: "Failed",
}

let runs = $state<LogRunSummary[]>([])
let failure = $state("")
let generation = 0

let request = $derived(
  JSON.stringify([
    context,
    workspaceId,
    workspaceUid,
    operationRunId,
    operationState,
  ]),
)

async function load() {
  const current = ++generation
  try {
    const res = await workspaceLogRuns({ context, workspaceId, workspaceUid })
    if (current !== generation) return
    runs = res?.runs ?? []
    failure = ""
  } catch (error) {
    if (current === generation) failure = extractErrorMessage(error)
  }
}

$effect(() => {
  void request
  void load()
})

function title(run: LogRunSummary): string {
  return COMMANDS[run.command] ?? run.command
}
</script>

<section aria-labelledby="workspace-history-title">
  <h2 id="workspace-history-title" class="border-b border-foreground pb-1 font-mono text-xs uppercase tracking-wider text-muted-foreground">History</h2>
  {#if failure}
    <p class="py-3 text-sm text-destructive" role="alert">Could not load the history: {failure}</p>
  {:else if runs.length === 0}
    <p class="py-3 text-sm text-muted-foreground">Nothing has happened here yet.</p>
  {:else}
    <ul class="divide-y border-b">
      {#each runs as run (run.runId)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-1 py-2.5 text-sm">
          {#if run.commandState === "failed"}<CircleX class="size-4 text-destructive" aria-hidden="true" />
          {:else if run.commandState === "running"}<LoaderCircle class="size-4 text-muted-foreground" aria-hidden="true" />
          {:else}<CircleCheck class="size-4 text-muted-foreground" aria-hidden="true" />{/if}
          <span class="w-20 font-medium">{title(run)}</span>
          <span class="w-28 text-muted-foreground">{STATES[run.commandState] ?? run.commandState}</span>
          <span class="flex-1 text-muted-foreground">{formatTimestamp(run.createdAt)}</span>
          <Button variant="ghost" size="sm" href="#{workspaceLogsRoute(workspaceId, { context, runId: run.runId })}">View output</Button>
        </li>
      {/each}
    </ul>
  {/if}
</section>
