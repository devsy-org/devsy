<script lang="ts">
import { goto } from "$lib/router.js"
import { Button } from "$lib/components/ui/button/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import { machineStart, machineStop, machineDelete } from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { Machine } from "$lib/types/index.js"
import { timeAgo } from "$lib/utils/time.js"

let { machine }: { machine: Machine } = $props()
let confirmDeleteOpen = $state(false)
let deleting = $state(false)
let acting = $state(false)

let isRunning = $derived(machine.status?.toLowerCase() === "running")
let isStopped = $derived(
  !machine.status ||
    machine.status.toLowerCase() === "stopped" ||
    machine.status.toLowerCase() === "notfound",
)

async function handleStart(e: Event) {
  e.stopPropagation()
  acting = true
  try {
    await machineStart(machine.id)
    toasts.success(`Started ${machine.id}`)
  } catch (err) {
    toasts.error(`Failed to start: ${extractErrorMessage(err)}`)
  } finally {
    acting = false
  }
}

async function handleStop(e: Event) {
  e.stopPropagation()
  acting = true
  try {
    await machineStop(machine.id)
    toasts.success(`Stopped ${machine.id}`)
  } catch (err) {
    toasts.error(`Failed to stop: ${extractErrorMessage(err)}`)
  } finally {
    acting = false
  }
}

function openDeleteConfirm(e: Event) {
  e.stopPropagation()
  confirmDeleteOpen = true
}

async function handleDelete() {
  deleting = true
  try {
    await machineDelete(machine.id)
    toasts.success(`Deleted ${machine.id}`)
    confirmDeleteOpen = false
  } catch (err) {
    toasts.error(`Failed to delete: ${extractErrorMessage(err)}`)
  } finally {
    deleting = false
  }
}
</script>

<div
  class="relative w-full rounded-lg border bg-card p-4 text-card-foreground shadow-sm transition-colors hover:bg-accent/50"
>
  <div class="flex items-start justify-between gap-2">
    <h3 class="min-w-0 font-semibold">
      <button
        type="button"
        class="block max-w-full text-left [overflow-wrap:anywhere] after:absolute after:inset-0 after:rounded-lg"
        onclick={() => goto(`/machines/${machine.id}`)}
      >
        {machine.id}
      </button>
    </h3>
    {#if machine.status}
      <span class={badgeVariants({ variant: isRunning ? "default" : "outline" })}>{machine.status}</span>
    {/if}
  </div>

  <div class="mt-2 flex flex-wrap items-center gap-2">
    {#if machine.provider?.name}
      <span class={badgeVariants({ variant: "secondary" })}>{machine.provider.name}</span>
    {/if}
    <span class="text-xs text-muted-foreground">
      Created {timeAgo(machine.creationTimestamp)}
    </span>
  </div>

  <div class="relative mt-3 flex w-fit gap-2">
    {#if isStopped}
      <Button size="sm" onclick={handleStart} disabled={acting}>
        {acting ? "Starting..." : "Start"}
      </Button>
    {/if}
    {#if isRunning}
      <Button variant="outline" size="sm" onclick={handleStop} disabled={acting}>
        {acting ? "Stopping..." : "Stop"}
      </Button>
    {/if}
    <Button variant="destructive" size="sm" onclick={openDeleteConfirm} disabled={acting || isRunning} title={isRunning ? "Stop the machine before deleting" : undefined}>Delete</Button>
  </div>
</div>

<ConfirmDialog
  bind:open={confirmDeleteOpen}
  title="Delete machine"
  description="This will permanently delete machine '{machine.id}'. This action cannot be undone."
  confirmLabel="Delete"
  loading={deleting}
  onconfirm={handleDelete}
/>
