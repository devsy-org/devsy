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
let provider = $state("all")
let reviewing = $state<string>()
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
let needle = $derived(query.trim().toLowerCase())
let providerNames = $derived(
  [
    ...new Set(
      $inboxItems
        .map((item) => item.workspace?.provider?.name?.trim() || item.provider)
        .filter((name): name is string => !!name),
    ),
  ].sort(),
)
let eligible = $derived(
  $inboxItems.filter((item) => {
    const name = item.workspace?.provider?.name?.trim() || item.provider
    return (
      (provider === "all" ||
        (provider === "unknown" ? !name : `provider:${name}` === provider)) &&
      [item.title, item.detail, item.note].some((text) =>
        text?.toLowerCase().includes(needle),
      )
    )
  }),
)
let groups = $derived(
  GROUPS.map((group) => ({
    ...group,
    items: $inboxItems.filter((item) => item.group === group.id),
    count: eligible.filter((item) => item.group === group.id).length,
  })),
)
let filtering = $derived(
  needle !== "" || selected !== "all" || provider !== "all",
)
let matches = $derived(
  new Set(
    eligible
      .filter((item) => selected === "all" || item.group === selected)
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
  provider = "all"
  searchInput?.focus()
}

$effect(() => {
  void $activeContext
  query = ""
  selected = "all"
  provider = "all"
  reviewing = undefined
})

$effect(() => {
  if (reviewing && !matches.has(reviewing)) reviewing = undefined
})

$effect(() => {
  for (const workspace of $workspaces) void checkWorkspaceHealth(workspace)
})

onMount(() => {
  void refreshComparisons()
})
</script>

<div class="mx-auto flex w-full min-h-0 max-w-5xl flex-1 flex-col gap-4 overflow-y-auto">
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
      <div class="space-y-2.5">
        <div role="group" aria-label="Filter by group" class="flex w-fit max-w-full flex-wrap gap-0.5 rounded-lg border bg-muted/40 p-0.5">
          {#each [{ id: "all" as const, label: "All", count: eligible.length }, ...groups] as group (group.id)}
            <button type="button" class="inline-flex h-8 items-center gap-1.5 rounded-md border border-transparent px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-background/70 hover:text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring aria-pressed:border-ring/35 aria-pressed:bg-ring/10 aria-pressed:text-foreground" aria-pressed={selected === group.id} onclick={() => (selected = group.id)}>
              {group.label}
              <span class="rounded-sm bg-muted px-1 font-mono text-[0.6875rem] leading-4 tabular-nums">{group.count}</span>
            </button>
          {/each}
        </div>
        <div role="search" aria-label="Inbox" class="flex flex-wrap items-center gap-2">
          <Input
            bind:ref={searchInput}
            bind:value={query}
            type="search"
            aria-label="Search the Inbox"
            placeholder="Search by workspace, question or task"
            class="h-8 min-w-0 flex-[1_1_14rem] text-sm"
          />
          <label class="flex items-center gap-2 text-xs text-muted-foreground">
            Provider
            <select bind:value={provider} aria-label="Filter by provider" class="h-8 min-w-36 rounded-md border bg-background px-2 text-sm text-foreground">
              <option value="all">All providers</option>
              {#each providerNames as name (name)}
                <option value="provider:{name}">{name}</option>
              {/each}
              <option value="unknown">Unspecified or mixed</option>
            </select>
          </label>
        </div>
        <p role="status" class="sr-only">
          {filtering ? `Showing ${matches.size} of ${$inboxItems.length} Inbox items` : ""}
        </p>
      </div>
    {/if}

    {#each sections as group (group.id)}
      <section aria-labelledby="inbox-{group.id}" hidden={group.shown === 0}>
        <div class="flex items-baseline justify-between border-b pb-1.5">
          <h2 id="inbox-{group.id}" class="text-xs font-semibold text-muted-foreground">{group.label}</h2>
          {#if group.shown !== group.items.length}
            <span class="font-mono text-xs tabular-nums text-muted-foreground">{group.shown} of {group.items.length}</span>
          {/if}
        </div>
        <ul class="border-b [&>li:not([hidden])~li:not([hidden])]:border-t">
          {#each group.items as item (item.key)}
            <InboxRow {item} hidden={!matches.has(item.key)} reviewing={reviewing === item.key} onReview={(open) => (reviewing = open ? item.key : undefined)} />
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
        <p class="mt-1 text-sm text-muted-foreground">Nothing in the Inbox matches these filters.</p>
        <Button variant="link" onclick={clearFilters}>Clear filters</Button>
      </div>
    {/if}
  {/if}
</div>
