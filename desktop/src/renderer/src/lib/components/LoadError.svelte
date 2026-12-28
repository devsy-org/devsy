<script lang="ts">
import { AlertCircle, FolderOpen, RotateCw } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { logsOpen, stateReload } from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"

let {
  title,
  message,
  onRetry,
  class: className = "",
}: {
  title: string
  message: string
  onRetry?: () => unknown
  class?: string
} = $props()

let retrying = $state(false)

async function retry() {
  retrying = true
  try {
    await (onRetry ? onRetry() : stateReload())
  } catch (error) {
    toasts.error(`Could not retry: ${extractErrorMessage(error)}`)
  } finally {
    retrying = false
  }
}

async function openLogs() {
  try {
    await logsOpen()
  } catch (error) {
    toasts.error(
      `Could not open the logs folder: ${extractErrorMessage(error)}`,
    )
  }
}
</script>

<div
  class="rounded-lg border border-destructive/40 bg-destructive/5 p-4 text-left {className}"
  role="alert"
>
  <div class="flex items-start gap-3">
    <AlertCircle class="mt-0.5 size-5 shrink-0 text-destructive" />
    <div class="min-w-0 space-y-1">
      <p class="text-sm font-medium">{title}</p>
      <p class="text-sm text-muted-foreground [overflow-wrap:anywhere]">{message}</p>
      <div class="flex flex-wrap gap-2 pt-2">
        <Button variant="outline" size="sm" disabled={retrying} onclick={retry}>
          <RotateCw class="h-4 w-4" aria-hidden="true" />
          {retrying ? "Trying again…" : "Try again"}
        </Button>
        <Button variant="ghost" size="sm" onclick={openLogs}>
          <FolderOpen class="h-4 w-4" aria-hidden="true" />
          Open logs
        </Button>
      </div>
    </div>
  </div>
</div>
