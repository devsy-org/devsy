<script lang="ts">
import { AlertTriangle } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { workspaceLogLatestHooks } from "$lib/ipc/commands.js"
import { goto } from "$lib/router.js"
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
  <div role="status" class="flex flex-col gap-3 rounded-lg border border-amber-500/40 bg-amber-500/10 p-4 sm:flex-row sm:items-center sm:justify-between">
    <div class="flex min-w-0 items-start gap-2 text-sm">
      <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0 text-amber-700 dark:text-amber-400" aria-hidden="true" />
      <p class="min-w-0 font-medium text-amber-700 [overflow-wrap:anywhere] dark:text-amber-400">
        {failure.hook} failed{failure.exitCode === undefined ? "" : ` (exit ${failure.exitCode})`}
      </p>
    </div>
    <Button variant="outline" size="sm" class="shrink-0" onclick={viewOutput}>View output</Button>
  </div>
{/if}
