<script lang="ts">
import SetupHistory from "$lib/components/log/SetupHistory.svelte"
import {
  activeContext,
  contextsLoading,
  contextsLoadError,
} from "$lib/stores/contexts.js"
import WorkspaceSignals from "$lib/components/workspace/WorkspaceSignals.svelte"
import WorkspaceOperation from "$lib/components/workspace/WorkspaceOperation.svelte"
import WslWorkspaces from "$lib/components/workspace/WslWorkspaces.svelte"
import {
  presentWorkspaceStatus,
  workspaceJobBusy,
  workspaceJobInterruptible,
} from "$shared/workspace-operation.js"
import {
  availableActions,
  openWorkspaceEditor,
  openWorkspaceTerminal,
  startWorkspace,
  stopWorkspace,
} from "$lib/utils/workspaceActions.js"
import { describeWorkspaceSource } from "$lib/utils/workspace-source.js"
import {
  ArrowDownAZ,
  Box,
  Clock,
  ChevronsUpDown,
  Ellipsis,
  History,
  Monitor,
  Play,
  SearchX,
  Square,
  SquareTerminal,
  Trash2,
} from "@lucide/svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { goto, querystring, replace } from "$lib/router.js"
import { Button } from "$lib/components/ui/button/index.js"
import * as DropdownMenu from "$lib/components/ui/dropdown-menu/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import * as Table from "$lib/components/ui/table/index.js"
import TableSkeleton from "$lib/components/ui/skeleton/TableSkeleton.svelte"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import WorkspaceWizard from "$lib/components/workspace/WorkspaceWizard.svelte"
import { workspaceDelete } from "$lib/ipc/commands.js"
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
import { workspaceView } from "$lib/stores/workspace-view.js"
import { setupFailures } from "$lib/stores/workspace-health.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import { isLinkableSource } from "$shared/open-link.js"
import {
  workspaceLabel,
  workspaceMatchesQuery,
} from "$lib/utils/workspaceLabel.js"

let createSheetOpen = $state(false)
let linkedSource = $state("")
$effect(() => {
  if (!createSheetOpen) linkedSource = ""
})
const PAGE_SIZE = 50
let search = $state($workspaceView.search)

$effect(() => {
  const params = new URLSearchParams($querystring ?? "")
  if (params.get("create") !== "true") return
  createSheetOpen = true
  const source = params.get("source")
  linkedSource = isLinkableSource(source) ? source : ""
  const provider = params.get("provider")
  const query = provider ? `?${new URLSearchParams({ provider })}` : ""
  void replace(`/workspaces${query}`)
})
let sortBy = $state($workspaceView.sortBy)
let stateFilter = $state<"all" | "running" | "stopped" | "attention">(
  $workspaceView.runningOnly ? "running" : "all",
)
let providerFilter = $state("")
let lastContext = $activeContext
$effect(() => {
  if ($activeContext !== lastContext) {
    lastContext = $activeContext
    search = ""
    sortBy = "recent"
    stateFilter = "all"
    providerFilter = ""
  }
})
$effect(() => {
  workspaceView.set({ search, sortBy, runningOnly: stateFilter === "running" })
})
let providers = $derived(
  [...new Set($workspaces.map((ws) => ws.provider?.name || "Unknown"))].sort(),
)

function isActive(ws: Workspace): boolean {
  const job = $workspaceJobs[ws.id]
  return (
    ws.status?.toLowerCase() === "running" ||
    (!!job && presentWorkspaceStatus({ job }).busy)
  )
}

let actingOn = $state<string | null>(null)
let confirmDeleteId = $state<string | null>(null)
let confirmDeleteLabel = $derived.by(() => {
  const target = $workspaces.find((ws) => ws.id === confirmDeleteId)
  return target ? workspaceLabel(target) : (confirmDeleteId ?? "")
})
let confirmDeleteOpen = $state(false)
let deleting = $state(false)

function needsAttention(ws: Workspace): boolean {
  return !!(ws.statusError || ws.setupFailure || $setupFailures[ws.id])
}

let matching = $derived.by(() => {
  const q = search.toLowerCase()
  return $workspaces.filter((ws) => {
    if (providerFilter && (ws.provider?.name || "Unknown") !== providerFilter)
      return false
    if (!q) return true
    return (
      workspaceMatchesQuery(ws, q) ||
      (ws.source?.gitRepository ?? "").toLowerCase().includes(q) ||
      (ws.source?.gitBranch ?? "").toLowerCase().includes(q) ||
      (ws.source?.localFolder ?? "").toLowerCase().includes(q) ||
      (ws.source?.image ?? "").toLowerCase().includes(q) ||
      (ws.provider?.name ?? "").toLowerCase().includes(q) ||
      (ws.ide?.name ?? "").toLowerCase().includes(q)
    )
  })
})
let runningCount = $derived(matching.filter(isActive).length)
let stoppedCount = $derived(
  matching.filter(
    (ws) => ws.status?.toLowerCase() === "stopped" && !isActive(ws),
  ).length,
)
let attentionCount = $derived(matching.filter(needsAttention).length)
let filtered = $derived.by(() => {
  let list = matching.filter((ws) => {
    if (stateFilter === "running") return isActive(ws)
    if (stateFilter === "stopped")
      return ws.status?.toLowerCase() === "stopped" && !isActive(ws)
    if (stateFilter === "attention") return needsAttention(ws)
    return true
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

let shownCount = $state(PAGE_SIZE)
let shown = $derived(filtered.slice(0, shownCount))
let hiddenCount = $derived(filtered.length - shown.length)
$effect(() => {
  void [search, sortBy, stateFilter, providerFilter]
  shownCount = PAGE_SIZE
})

async function act(ws: Workspace, run: (ws: Workspace) => Promise<void>) {
  actingOn = ws.id
  try {
    await run(ws)
  } finally {
    actingOn = null
  }
}

function sourceSummary(ws: Workspace): string {
  if (!ws.source) return ""
  return describeWorkspaceSource(ws.source)
    .value.replace(/^https?:\/\//, "")
    .replace(/\.git$/, "")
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

{#if new URLSearchParams($querystring).get("history") === "true"}
  {#if $contextsLoading}
    <p role="status">Loading context…</p>
  {:else if !$activeContext}
    <LoadError title="Could not open setup history" message={$contextsLoadError || "No active context."} />
  {:else}
    {#key $activeContext}
      <SetupHistory context={$activeContext} />
    {/key}
  {/if}
{:else}
<div class="space-y-6">
  <div class="flex flex-wrap items-center justify-between gap-2">
    <h1 class="text-2xl font-bold">Workspaces</h1>
    <div class="flex items-center gap-2">
      <Button href="#/workspaces?history=true" variant="outline"><History /> Setup history</Button>
      <Button onclick={() => (createSheetOpen = true)}>Create workspace</Button>
    </div>
  </div>

  {#if !$workspacesLoading && $comparisonsReady && (!$workspacesLoadError || $workspaces.length > 0)}
    <section aria-label="Workspace overview" class="space-y-2">
      <div class="inline-flex max-w-full flex-wrap gap-1 rounded-md border p-1" aria-label="Workspace status filters">
        {#each [{ value: "all", label: "All", count: matching.length }, { value: "running", label: "Running", count: runningCount }, { value: "stopped", label: "Stopped", count: stoppedCount }, { value: "attention", label: "Needs attention", count: attentionCount }] as filter}
          <button type="button" aria-pressed={stateFilter === filter.value} onclick={() => (stateFilter = filter.value as typeof stateFilter)} class="rounded px-3 py-1.5 text-sm transition-colors hover:bg-accent aria-pressed:bg-accent aria-pressed:font-medium">
            <span>{filter.count}</span> <span>{filter.label}</span>
          </button>
        {/each}
      </div>
      {#if $workspacesLoadError}<p class="text-sm text-muted-foreground">Data may be out of date</p>{/if}
    </section>
  {/if}

  <div class="flex flex-wrap items-center gap-2">
    <Input
      placeholder="Search by name, source, branch, provider, IDE"
      value={search}
      oninput={(e) => (search = e.currentTarget.value)}
      class="min-w-48 flex-1"
    />
    <label class="flex items-center gap-2 text-sm">
      <span class="sr-only">Provider</span>
      <select aria-label="Filter by provider" bind:value={providerFilter} class="rounded-md border bg-background px-3 py-2">
        <option value="">All providers</option>
        {#each providers as provider}
          <option value={provider}>{provider}</option>
        {/each}
      </select>
    </label>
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
    <TableSkeleton rows={5} columns={5} />
  {:else if $workspacesLoadError && $workspaces.length === 0}
    <LoadError title="Could not load workspaces" message={$workspacesLoadError} />
  {:else if filtered.length === 0}
    <div class="flex flex-col items-center justify-center gap-4 py-16 text-center">
      {#if search}
        <SearchX class="h-10 w-10 text-muted-foreground" />
        <p class="text-muted-foreground">No workspaces match your search.</p>
      {:else if (stateFilter !== "all" || providerFilter) && $workspaces.length > 0}
        <Box class="h-10 w-10 text-muted-foreground" />
        <p class="text-muted-foreground">No workspaces match these filters.</p>
        <Button variant="outline" onclick={() => { stateFilter = "all"; providerFilter = "" }}>Show all workspaces</Button>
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
            <Table.Head>Runs on</Table.Head>
            <Table.Head>Status</Table.Head>
            <Table.Head>Last Used</Table.Head>
            <Table.Head class="w-px"><span class="sr-only">Actions</span></Table.Head>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {#each shown as ws (ws.id)}
            {@const busy = actingOn === ws.id || workspaceJobBusy($workspaceJobs[ws.id])}
            {@const can = availableActions(ws, $workspaceJobs[ws.id])}
            {@const label = workspaceLabel(ws)}
            {@const source = sourceSummary(ws)}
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
                {#if source}
                  <span class="block max-w-72 truncate text-xs font-normal text-muted-foreground" title={source}>{source}</span>
                {/if}
              </Table.Cell>
              <Table.Cell>
                <span class="block whitespace-nowrap">{ws.provider?.name ?? ""}</span>
                {#if ws.ide?.name && ws.ide.name !== "none"}
                  <span class="block whitespace-nowrap text-xs text-muted-foreground">{ws.ide.name}</span>
                {/if}
              </Table.Cell>
              <Table.Cell>
                <div class="flex flex-wrap items-center gap-1.5">
                  <WorkspaceOperation id={ws.id} status={ws.status} statusError={ws.statusError} density="compact" />
                  <WorkspaceSignals workspace={ws} />
                  {#if $setupFailures[ws.id]}
                    {@const failure = $setupFailures[ws.id]}
                    <Button variant="link" size="sm" class="h-auto p-0" aria-label="View setup output for {label}" onclick={(e: MouseEvent) => { e.stopPropagation(); goto(workspaceLogsRoute(ws.id, { context: ws.context ?? "default", runId: failure.runId, invocationId: failure.invocationId })) }}>View output</Button>
                  {/if}
                </div>
              </Table.Cell>
              <Table.Cell class="text-sm text-muted-foreground">{timeAgo(ws.lastUsed)}</Table.Cell>
              <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
              <Table.Cell onclick={(e: MouseEvent) => e.stopPropagation()}>
                <div class="flex items-center justify-end gap-1">
                  {#if can.editor}
                    <Button variant="outline" size="sm" disabled={busy} aria-label="Open {label} in editor" onclick={() => act(ws, openWorkspaceEditor)}>
                      <Monitor class="mr-1.5 h-4 w-4" />
                      Open
                    </Button>
                  {/if}
                  {#if can.terminal}
                    <Button variant="ghost" size="icon" class="h-8 w-8" disabled={busy} title="Open terminal" aria-label="Open terminal in {label}" onclick={() => act(ws, openWorkspaceTerminal)}>
                      <SquareTerminal class="h-4 w-4" />
                    </Button>
                  {/if}
                  {#if can.stop}
                    <Button variant="ghost" size="icon" class="h-8 w-8" disabled={actingOn === ws.id && !workspaceJobInterruptible($workspaceJobs[ws.id])} title="Stop" aria-label="Stop {label}" onclick={() => act(ws, stopWorkspace)}>
                      <Square class="h-4 w-4" />
                    </Button>
                  {/if}
                  {#if can.start}
                    <Button variant="outline" size="sm" disabled={busy} aria-label="Start {label}" onclick={() => act(ws, startWorkspace)}>
                      <Play class="mr-1.5 h-4 w-4" />
                      Start
                    </Button>
                  {/if}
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
                      <DropdownMenu.Item onclick={() => goto(`/workspaces/${ws.id}`)}>
                        <Box class="mr-2 h-4 w-4" />
                        View details
                      </DropdownMenu.Item>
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
                </div>
              </Table.Cell>
            </Table.Row>
          {/each}
        </Table.Body>
      </Table.Root>
    </div>
    {#if hiddenCount > 0}
      <div class="flex justify-center">
        <Button variant="outline" onclick={() => (shownCount += PAGE_SIZE)}>
          Show more workspaces ({hiddenCount})
        </Button>
      </div>
    {/if}
  {/if}

  <WslWorkspaces {search} />
</div>
{/if}

<ConfirmDialog
  bind:open={confirmDeleteOpen}
  title="Delete workspace"
  description="This action permanently deletes workspace '{confirmDeleteLabel}' and all associated data. This action cannot be undone."
  confirmLabel="Delete"
  loading={deleting}
  onconfirm={handleDelete}
/>

<WorkspaceWizard bind:open={createSheetOpen} {linkedSource} />
