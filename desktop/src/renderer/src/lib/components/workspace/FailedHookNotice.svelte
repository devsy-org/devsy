<script lang="ts">
import { AlertTriangle } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { workspaceLogLatestHooks } from "$lib/ipc/commands.js"
import { goto } from "$lib/router.js"
import { recordHookFailure } from "$lib/stores/workspace-health.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import type { LatestHookFailure } from "$shared/workspace-logs.js"

const FIRST_DELAY_MS = 3_000
const MAX_DELAY_MS = 30_000

let {
  context,
  workspaceId,
  workspaceUid = undefined,
  busy = false,
}: {
  context: string
  workspaceId: string
  workspaceUid?: string
  busy?: boolean
} = $props()

let failure = $state<LatestHookFailure | undefined>()

$effect(() => {
  const request = { context, workspaceId, workspaceUid }
  failure = undefined
  if (busy) return
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let delay = FIRST_DELAY_MS
  const check = async () => {
    const latest = await workspaceLogLatestHooks(request).catch(() => null)
    if (stopped) return
    failure = latest?.failure
    if (latest)
      recordHookFailure(
        { id: workspaceId, context, uid: workspaceUid },
        latest.failure,
      )
    if (latest && !latest.settled) {
      timer = setTimeout(check, delay)
      delay = Math.min(delay * 2, MAX_DELAY_MS)
    }
  }
  void check()
  return () => {
    stopped = true
    clearTimeout(timer)
  }
})

function viewOutput() {
  if (!failure) return
  goto(
    workspaceLogsRoute(workspaceId, {
      context,
      runId: failure.runId,
      invocationId: failure.invocationId,
    }),
  )
}
</script>

{#if failure}
  <div role="status" data-slot="workspace-notice" class="flex flex-col gap-2 border-l-2 border-amber-500 pl-3 sm:flex-row sm:items-center sm:justify-between">
    <div class="min-w-0 text-sm">
      <p class="flex items-center gap-2 font-medium text-amber-700 [overflow-wrap:anywhere] dark:text-amber-400">
        <AlertTriangle class="h-4 w-4 shrink-0" aria-hidden="true" />
        {failure.hook} failed{failure.exitCode === undefined ? "" : ` (exit ${failure.exitCode})`}
      </p>
      <p class="text-muted-foreground">The workspace is running, but this setup command did not finish, so tools it installs may be missing.</p>
    </div>
    <Button variant="outline" size="sm" class="shrink-0" onclick={viewOutput}>View output</Button>
  </div>
{/if}
