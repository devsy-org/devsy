<script lang="ts">
import InboxRow from "$lib/components/inbox/InboxRow.svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Skeleton } from "$lib/components/ui/skeleton/index.js"
import {
  comparisonsReady,
  refreshComparisons,
  userWorkspaces as workspaces,
} from "$lib/stores/comparisons.js"
import { activeContext, contexts } from "$lib/stores/contexts.js"
import { agentTasks, retryAgentTasks } from "$lib/stores/agent-tasks.js"
import { type InboxGroup, inboxItems } from "$lib/stores/inbox.js"
import {
  providers,
  providersLoadError,
  providersLoading,
} from "$lib/stores/providers.js"
import {
  workspacesLoadError,
  workspacesLoading,
} from "$lib/stores/workspaces.js"
import { checkWorkspaceHealth } from "$lib/stores/workspace-health.js"
import { goto } from "$lib/router.js"
import { onMount } from "svelte"

const GROUPS: { id: InboxGroup; label: string }[] = [
  { id: "waiting", label: "Waiting on you" },
  { id: "review", label: "Ready to review" },
  { id: "working", label: "Working" },
  { id: "upcoming", label: "Coming up" },
]

let query = $state("")
let selected = $state<InboxGroup | "all">("all")
let searchInput = $state<HTMLInputElement | null>(null)

let loading = $derived(
  $workspacesLoading || $providersLoading || !$comparisonsReady,
)
let refreshFailed = $derived(
  $agentTasks.refreshFailed &&
    (!$agentTasks.context || $agentTasks.context === $activeContext),
)
let needsProvider = $derived(
  !($providersLoadError && $providers.length === 0) &&
    !($workspacesLoadError && $providers.length === 0) &&
    !$providers.some((p) => p.state?.initialized === true),
)
let running = $derived(
  $workspaces.filter((ws) => ws.status?.toLowerCase() === "running").length,
)
let groups = $derived(
  GROUPS.map((group) => ({
    ...group,
    items: $inboxItems.filter((item) => item.group === group.id),
  })),
)
let needle = $derived(query.trim().toLowerCase())
let filtering = $derived(needle !== "" || selected !== "all")
let matches = $derived(
  new Set(
    $inboxItems
      .filter(
        (item) =>
          (selected === "all" || item.group === selected) &&
          [item.title, item.detail, item.note].some((text) =>
            text?.toLowerCase().includes(needle),
          ),
      )
      .map((item) => item.key),
  ),
)
let sections = $derived(
  groups
    .filter((group) => group.items.length > 0)
    .map((group) => ({
      ...group,
      shown: group.items.filter((item) => matches.has(item.key)).length,
    })),
)

function clearFilters() {
  query = ""
  selected = "all"
  searchInput?.focus()
}

$effect(() => {
  void $activeContext
  query = ""
  selected = "all"
})

$effect(() => {
  for (const workspace of $workspaces) void checkWorkspaceHealth(workspace)
})

onMount(() => {
  void refreshComparisons()
})
</script>

<div class="mx-auto flex w-full min-h-0 max-w-5xl flex-1 flex-col gap-6 overflow-y-auto">
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <h1 class="text-2xl font-semibold tracking-tight">Inbox</h1>
      {#if $contexts.length > 1 && $activeContext}
        <p class="text-sm text-muted-foreground">Context {$activeContext}</p>
      {/if}
    </div>
    {#if !loading && !needsProvider}
      <Button variant="outline" onclick={() => goto("/workspaces?create=true")}>New workspace</Button>
    {/if}
  </div>

  {#if refreshFailed}
    <div role="alert" class="rounded-lg border p-4">
      <p class="font-medium">Could not refresh agent tasks</p>
      <p class="text-sm text-muted-foreground">Last known tasks may be out of date.</p>
      <Button variant="outline" size="sm" class="mt-2" onclick={retryAgentTasks}>Retry</Button>
    </div>
  {/if}

  {#if $workspacesLoadError}
    <LoadError title="Could not load workspaces" message={$workspacesLoadError} />
  {/if}
  {#if $providersLoadError}
    <LoadError title="Could not load providers" message={$providersLoadError} />
  {/if}

  {#if loading}
    <div class="space-y-3">
      {#each Array(3) as _}
        <Skeleton class="h-10 w-full" />
      {/each}
    </div>
  {:else}
    {#if needsProvider}
      <div class="rounded-lg border bg-card p-6">
        <h2 class="text-lg font-semibold">
          {$providers.length === 0 ? "Add a provider to get started" : "Finish setting up a provider"}
        </h2>
        <p class="mt-1 max-w-prose text-sm text-muted-foreground">
          A provider is where your workspaces run, such as Docker on this computer, a remote machine or a cloud account. You need one before you can create a workspace.
        </p>
        <Button class="mt-4" onclick={() => goto($providers.length === 0 ? "/providers/add" : "/providers")}>
          {$providers.length === 0 ? "Add provider" : "Open providers"}
        </Button>
      </div>
    {/if}

    {#if $inboxItems.length > 0 || filtering}
      <div role="search" aria-label="Inbox" class="flex flex-wrap items-center gap-2 p-1">
        <Input
          bind:ref={searchInput}
          bind:value={query}
          type="search"
          aria-label="Search the Inbox"
          placeholder="Search by workspace, question or task"
          class="h-8 min-w-48 flex-1 text-sm"
        />
        <div role="group" aria-label="Filter by group" class="flex flex-wrap gap-1">
          <Button variant={selected === "all" ? "secondary" : "ghost"} size="sm" aria-pressed={selected === "all"} onclick={() => (selected = "all")}>All</Button>
          {#each groups as group (group.id)}
            <Button variant={selected === group.id ? "secondary" : "ghost"} size="sm" aria-pressed={selected === group.id} onclick={() => (selected = group.id)}>
              {group.label}
              <span class="font-mono text-xs tabular-nums text-muted-foreground">{group.items.length}</span>
            </Button>
          {/each}
        </div>
        <p role="status" class="sr-only">
          {filtering ? `Showing ${matches.size} of ${$inboxItems.length} Inbox items` : ""}
        </p>
      </div>
    {/if}

    {#each sections as group (group.id)}
      <section aria-labelledby="inbox-{group.id}" hidden={group.shown === 0}>
        <div class="flex items-baseline justify-between border-b border-foreground pb-1">
          <h2 id="inbox-{group.id}" class="font-mono text-xs uppercase tracking-wider text-muted-foreground">{group.label}</h2>
          <span class="font-mono text-xs tabular-nums text-muted-foreground">{group.shown === group.items.length ? group.items.length : `${group.shown} of ${group.items.length}`}</span>
        </div>
        <ul class="border-b [&>li:not([hidden])~li:not([hidden])]:border-t">
          {#each group.items as item (item.key)}
            <InboxRow {item} hidden={!matches.has(item.key)} />
          {/each}
        </ul>
      </section>
    {/each}

    {#if $inboxItems.length === 0}
      {#if !needsProvider && !$workspacesLoadError && !refreshFailed}
        <div class="rounded-lg border border-dashed p-8 text-center">
          <p class="text-sm font-medium">Nothing needs you</p>
          <p class="mt-1 text-sm text-muted-foreground">Questions, changes to review and failures show up here.</p>
          {#if $workspaces.length > 0}
            <Button variant="link" href="#/workspaces">{running} of {$workspaces.length} workspaces running</Button>
          {/if}
        </div>
      {/if}
    {:else if matches.size === 0}
      <div class="rounded-lg border border-dashed p-8 text-center">
        <p class="text-sm font-medium">No matching items</p>
        <p class="mt-1 text-sm text-muted-foreground">Nothing in the Inbox matches this search and group.</p>
        <Button variant="link" onclick={clearFilters}>Clear filters</Button>
      </div>
    {/if}
  {/if}
</div>
