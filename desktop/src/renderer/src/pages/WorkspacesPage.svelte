<script lang="ts">
import WorkspaceSignals from "$lib/components/workspace/WorkspaceSignals.svelte"
import WorkspaceOperation from "$lib/components/workspace/WorkspaceOperation.svelte"
import {
  workspaceJobBusy,
  workspaceJobInterruptible,
} from "$shared/workspace-operation.js"
import {
  ArrowDownAZ,
  Box,
  Clock,
  ChevronsUpDown,
  Ellipsis,
  Play,
  SearchX,
  Square,
  Trash2,
} from "@lucide/svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { goto, querystring } from "$lib/router.js"
import { Button } from "$lib/components/ui/button/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import * as DropdownMenu from "$lib/components/ui/dropdown-menu/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import * as Table from "$lib/components/ui/table/index.js"
import TableSkeleton from "$lib/components/ui/skeleton/TableSkeleton.svelte"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import WorkspaceWizard from "$lib/components/workspace/WorkspaceWizard.svelte"
import {
  workspaceUp,
  workspaceStop,
  workspaceDelete,
} from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import {
  workspaceJobs,
  workspacesLoadError,
  workspacesLoading,
} from "$lib/stores/workspaces.js"
import {
  comparisonsReady,
  userWorkspaces as workspaces,
} from "$lib/stores/comparisons.js"
import type { Workspace } from "$lib/types/index.js"
import { timeAgo } from "$lib/utils/time.js"
import {
  workspaceLabel,
  workspaceMatchesQuery,
} from "$lib/utils/workspaceLabel.js"

let createSheetOpen = $state(false)
let search = $state("")

$effect(() => {
  const params = new URLSearchParams($querystring ?? "")
  if (params.get("create") === "true") {
    createSheetOpen = true
  }
})
let sortBy = $state<"recent" | "name">("recent")

let actingOn = $state<string | null>(null)
let confirmDeleteId = $state<string | null>(null)
let confirmDeleteLabel = $derived.by(() => {
  const target = $workspaces.find((ws) => ws.id === confirmDeleteId)
  return target ? workspaceLabel(target) : (confirmDeleteId ?? "")
})
let confirmDeleteOpen = $state(false)
let deleting = $state(false)

let filtered = $derived.by(() => {
  const q = search.toLowerCase()
  let list = $workspaces.filter((ws) => {
    if (!q) return true
    return (
      workspaceMatchesQuery(ws, q) ||
      (ws.source?.gitRepository ?? "").toLowerCase().includes(q) ||
      (ws.source?.localFolder ?? "").toLowerCase().includes(q) ||
      (ws.source?.image ?? "").toLowerCase().includes(q) ||
      (ws.provider?.name ?? "").toLowerCase().includes(q) ||
      (ws.ide?.name ?? "").toLowerCase().includes(q)
    )
  })

  if (sortBy === "name") {
    list = [...list].sort((a, b) =>
      workspaceLabel(a).localeCompare(workspaceLabel(b)),
    )
  } else {
    list = [...list].sort((a, b) => {
      const ta = a.lastUsed ? new Date(a.lastUsed).getTime() : 0
      const tb = b.lastUsed ? new Date(b.lastUsed).getTime() : 0
      return tb - ta
    })
  }

  return list
})

function isRunning(ws: Workspace) {
  return ws.status?.toLowerCase() === "running"
}

function isStopped(ws: Workspace) {
  return (
    !ws.status ||
    ws.status.toLowerCase() === "stopped" ||
    ws.status.toLowerCase() === "notfound" ||
    ws.status.toLowerCase() === "failed"
  )
}

async function handleStart(ws: Workspace) {
  actingOn = ws.id
  try {
    await workspaceUp({ source: ws.id })
  } catch (err) {
    toasts.error(`Failed to start: ${extractErrorMessage(err)}`)
  } finally {
    actingOn = null
  }
}

async function handleStop(ws: Workspace) {
  actingOn = ws.id
  try {
    await workspaceStop(ws.id)
  } catch (err) {
    toasts.error(`Failed to stop: ${extractErrorMessage(err)}`)
  } finally {
    actingOn = null
  }
}

async function handleDelete() {
  if (!confirmDeleteId) return
  deleting = true
  try {
    await workspaceDelete(confirmDeleteId)
    confirmDeleteOpen = false
    confirmDeleteId = null
  } catch (err) {
    toasts.error(`Failed to delete: ${extractErrorMessage(err)}`)
  } finally {
    deleting = false
  }
}
</script>

<div class="space-y-6">
  <div class="flex items-center justify-between">
    <h1 class="text-2xl font-bold">Workspaces</h1>
    <Button onclick={() => (createSheetOpen = true)}>Create Workspace</Button>
  </div>

  <div class="flex gap-2">
    <Input
      placeholder="Search by name, source, provider, IDE"
      value={search}
      oninput={(e) => (search = e.currentTarget.value)}
      class="flex-1"
    />
    <DropdownMenu.Root>
      <DropdownMenu.Trigger>
        {#snippet child({ props })}
          <Button variant="outline" class="w-36 justify-between" {...props}>
            {#if sortBy === "recent"}
              <Clock class="mr-2 h-4 w-4" /> Recent
            {:else}
              <ArrowDownAZ class="mr-2 h-4 w-4" /> Name
            {/if}
            <ChevronsUpDown class="ml-auto h-4 w-4 opacity-50" />
          </Button>
        {/snippet}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end">
        <DropdownMenu.RadioGroup bind:value={sortBy}>
          <DropdownMenu.RadioItem value="recent">
            <Clock class="mr-2 h-4 w-4" /> Recent
          </DropdownMenu.RadioItem>
          <DropdownMenu.RadioItem value="name">
            <ArrowDownAZ class="mr-2 h-4 w-4" /> Name
          </DropdownMenu.RadioItem>
        </DropdownMenu.RadioGroup>
      </DropdownMenu.Content>
    </DropdownMenu.Root>
  </div>

  {#if $workspacesLoadError && $workspaces.length > 0}
    <LoadError title="Could not refresh workspaces. This list may be out of date." message={$workspacesLoadError} />
  {/if}

  {#if $workspacesLoading || !$comparisonsReady}
    <TableSkeleton rows={5} columns={6} />
  {:else if $workspacesLoadError && $workspaces.length === 0}
    <LoadError title="Could not load workspaces" message={$workspacesLoadError} />
  {:else if filtered.length === 0}
    <div class="flex flex-col items-center justify-center gap-4 py-16 text-center">
      {#if search}
        <SearchX class="h-10 w-10 text-muted-foreground" />
        <p class="text-muted-foreground">No workspaces match your search.</p>
      {:else}
        <Box class="h-10 w-10 text-muted-foreground" />
        <p class="text-muted-foreground">No workspaces yet.</p>
        <Button onclick={() => (createSheetOpen = true)}>Create your first workspace</Button>
      {/if}
    </div>
  {:else}
    <div class="rounded-md border">
      <Table.Root>
        <Table.Header>
          <Table.Row>
            <Table.Head>Name</Table.Head>
            <Table.Head>Provider</Table.Head>
            <Table.Head>IDE</Table.Head>
            <Table.Head>Status</Table.Head>
            <Table.Head>Last Used</Table.Head>
            <Table.Head class="w-12"></Table.Head>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {#each filtered as ws (ws.id)}
            {@const busy = actingOn === ws.id || workspaceJobBusy($workspaceJobs[ws.id])}
            <Table.Row
              class="cursor-pointer"
              onclick={() => goto(`/workspaces/${ws.id}`)}
            >
              <Table.Cell class="min-w-40 whitespace-normal font-medium [overflow-wrap:anywhere]">
                <button
                  type="button"
                  class="text-left hover:underline"
                  onclick={(e: MouseEvent) => {
                    e.stopPropagation()
                    goto(`/workspaces/${ws.id}`)
                  }}
                >
                  {workspaceLabel(ws)}
                </button>
                {#if ws.displayName}
                  <span class="block text-xs font-normal text-muted-foreground">{ws.id}</span>
                {/if}
              </Table.Cell>
              <Table.Cell>
                {#if ws.provider?.name}
                  <span class="{badgeVariants({ variant: 'secondary' })} h-auto max-w-32 whitespace-normal [overflow-wrap:anywhere]">{ws.provider.name}</span>
                {/if}
              </Table.Cell>
              <Table.Cell>
                {#if ws.ide?.name}
                  <span class={badgeVariants({ variant: "outline" })}>{ws.ide.name}</span>
                {/if}
              </Table.Cell>
              <Table.Cell>
                <div class="flex flex-wrap items-center gap-1.5">
                  <WorkspaceOperation id={ws.id} status={ws.status} density="compact" />
                  <WorkspaceSignals workspace={ws} />
                </div>
              </Table.Cell>
              <Table.Cell class="text-sm text-muted-foreground">{timeAgo(ws.lastUsed)}</Table.Cell>
              <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
              <Table.Cell onclick={(e: MouseEvent) => e.stopPropagation()}>
                <DropdownMenu.Root>
                  <DropdownMenu.Trigger>
                    {#snippet child({ props })}
                      <Button {...props} variant="ghost" size="icon" class="h-8 w-8">
                        <Ellipsis class="h-4 w-4" />
                        <span class="sr-only">Actions</span>
                      </Button>
                    {/snippet}
                  </DropdownMenu.Trigger>
                  <DropdownMenu.Content align="end">
                    {#if isRunning(ws) || workspaceJobInterruptible($workspaceJobs[ws.id])}
                      <DropdownMenu.Item disabled={busy} onclick={() => goto(`/workspaces/${ws.id}?action=open-ide`)}>
                        <Play class="mr-2 h-4 w-4" />
                        Open IDE
                      </DropdownMenu.Item>
                      <DropdownMenu.Item onclick={() => handleStop(ws)} disabled={busy && !workspaceJobInterruptible($workspaceJobs[ws.id])}>
                        <Square class="mr-2 h-4 w-4" />
                        Stop
                      </DropdownMenu.Item>
                    {:else if isStopped(ws)}
                      <DropdownMenu.Item onclick={() => handleStart(ws)} disabled={busy}>
                        <Play class="mr-2 h-4 w-4" />
                        Start
                      </DropdownMenu.Item>
                    {/if}
                    <DropdownMenu.Separator />
                    <DropdownMenu.Item
                      class="text-destructive data-highlighted:text-destructive"
                      onclick={() => { confirmDeleteId = ws.id; confirmDeleteOpen = true }}
                      disabled={busy && !workspaceJobInterruptible($workspaceJobs[ws.id])}
                    >
                      <Trash2 class="mr-2 h-4 w-4" />
                      Delete
                    </DropdownMenu.Item>
                  </DropdownMenu.Content>
                </DropdownMenu.Root>
              </Table.Cell>
            </Table.Row>
          {/each}
        </Table.Body>
      </Table.Root>
    </div>
  {/if}
</div>

<ConfirmDialog
  bind:open={confirmDeleteOpen}
  title="Delete workspace"
  description="This action permanently deletes workspace '{confirmDeleteLabel}' and all associated data. This action cannot be undone."
  confirmLabel="Delete"
  loading={deleting}
  onconfirm={handleDelete}
/>

<WorkspaceWizard bind:open={createSheetOpen} />
