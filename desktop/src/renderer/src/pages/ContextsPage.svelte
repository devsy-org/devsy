<script lang="ts">
import LoadError from "$lib/components/LoadError.svelte"
import PageLayout from "$lib/components/layout/PageLayout.svelte"
import { Layers, Plus, Settings2, Search } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import CardSkeleton from "$lib/components/ui/skeleton/CardSkeleton.svelte"
import ContextSheet from "$lib/components/context/ContextSheet.svelte"
import {
  contexts,
  activeContext,
  contextsLoading,
  refreshContexts,
  contextsLoadError,
} from "$lib/stores/contexts.js"
import { contextUse, contextCreate } from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { trackEngagement } from "$lib/analytics.js"

let selectedContext = $state<string | null>(null)
let sheetOpen = $state(false)

let createDialogOpen = $state(false)
let newContextName = $state("")
let creating = $state(false)

let searchTerm = $state("")
let filteredContexts = $derived.by(() => {
  const q = searchTerm.trim().toLowerCase()
  let list = q
    ? $contexts.filter((c) => c.name.toLowerCase().includes(q))
    : [...$contexts]

  // Stable sort: active context first, then alphabetical by name
  const active = $activeContext
  list.sort((a, b) => {
    if (a.name === active && b.name !== active) return -1
    if (b.name === active && a.name !== active) return 1
    return a.name.localeCompare(b.name)
  })

  return list
})

let selectedCtx = $derived(
  selectedContext
    ? $contexts.find((c) => c.name === selectedContext)
    : undefined,
)

function openSheet(name: string) {
  selectedContext = name
  sheetOpen = true
}

async function handleUse(e: Event, name: string) {
  e.stopPropagation()
  try {
    await contextUse(name)
    trackEngagement("context_switch")
    toasts.success(`Switched to context "${name}"`)
  } catch (err) {
    toasts.error(`Failed to switch context: ${extractErrorMessage(err)}`)
  }
}

async function handleCreate() {
  const name = newContextName.trim()
  if (!name) return
  creating = true
  try {
    await contextCreate(name)
    await refreshContexts()
    toasts.success(`Context "${name}" created`)
    createDialogOpen = false
    newContextName = ""
  } catch (err) {
    toasts.error(`Failed to create context: ${extractErrorMessage(err)}`)
  } finally {
    creating = false
  }
}
</script>

<PageLayout title="Contexts" description="Keep separate sets of providers and options, for example for work and personal use.">
  {#snippet actions()}
    <Dialog.Root bind:open={createDialogOpen}>
      <Dialog.Trigger>
        {#snippet child({ props })}
          <Button {...props}>
            <Plus class="mr-2 h-4 w-4" />
            Create context
          </Button>
        {/snippet}
      </Dialog.Trigger>
      <Dialog.Content class="sm:max-w-md">
        <Dialog.Header>
          <Dialog.Title>Create context</Dialog.Title>
          <Dialog.Description>Create a new context to organize your workspace configurations.</Dialog.Description>
        </Dialog.Header>
        <form onsubmit={(e) => { e.preventDefault(); handleCreate() }} class="space-y-4">
          <div class="space-y-1.5">
            <Label>Name</Label>
            <Input
              placeholder="e.g. staging, production"
              value={newContextName}
              oninput={(e) => (newContextName = e.currentTarget.value)}
              disabled={creating}
            />
          </div>
          <Dialog.Footer>
            <Button type="button" variant="outline" onclick={() => (createDialogOpen = false)} disabled={creating}>Cancel</Button>
            <Button type="submit" disabled={creating || !newContextName.trim()}>
              {creating ? "Creating..." : "Create"}
            </Button>
          </Dialog.Footer>
        </form>
      </Dialog.Content>
    </Dialog.Root>
  {/snippet}

  {#if $contextsLoading}
    <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
      {#each Array(2) as _}
        <CardSkeleton />
      {/each}
    </div>
  {:else if $contextsLoadError && $contexts.length === 0}
    <LoadError title="Could not load contexts" message={$contextsLoadError} />
  {:else if $contexts.length === 0}
    <div class="flex flex-col items-center justify-center gap-4 py-16 text-center">
      <Layers class="h-10 w-10 text-muted-foreground" />
      <p class="text-muted-foreground">No contexts found.</p>
    </div>
  {:else}
    <div class="relative">
      <Search class="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        placeholder="Search contexts…"
        class="pl-9"
        value={searchTerm}
        oninput={(e) => (searchTerm = e.currentTarget.value)}
      />
    </div>
    {#if filteredContexts.length === 0}
      <div class="flex flex-col items-center justify-center gap-4 py-16 text-center">
        <Search class="h-10 w-10 text-muted-foreground" />
        <p class="text-muted-foreground">No contexts matching "{searchTerm}"</p>
      </div>
    {:else}
    <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
      {#each filteredContexts as ctx (ctx.name)}
        <div class="relative rounded-xl border bg-card p-6 text-card-foreground shadow-sm transition-colors hover:bg-accent/50 w-full">
        <button
          type="button"
          class="block w-full text-left outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:ring-2 focus-visible:after:ring-ring"
          onclick={() => openSheet(ctx.name)}
        >
          <div class="flex items-start justify-between gap-3">
            <div class="flex items-center gap-3 min-w-0">
              <Layers class="size-8 shrink-0 text-muted-foreground" />
              <h2 class="min-w-0 text-lg font-semibold [overflow-wrap:anywhere]">{ctx.name}</h2>
            </div>
            <div class="flex gap-1.5 shrink-0">
              {#if ctx.name === $activeContext}
                <span class={badgeVariants({ variant: "default" })}>active</span>
              {/if}
              {#if ctx.options && Object.keys(ctx.options).length > 0}
                <span class={badgeVariants({ variant: "outline" })}>{Object.keys(ctx.options).length} options</span>
              {/if}
            </div>
          </div>

          {#if ctx.options && Object.keys(ctx.options).length > 0}
            <p class="mt-2 text-sm text-muted-foreground truncate">
              {Object.entries(ctx.options).slice(0, 3).map(([k, v]) => `${k}: ${v}`).join(", ")}
            </p>
          {:else}
            <p class="mt-2 text-sm text-muted-foreground">No options configured</p>
          {/if}

        </button>
          {#if ctx.name !== $activeContext}
            <div class="pointer-events-none relative z-10 mt-4">
              <Button
                variant="outline"
                size="sm"
                class="pointer-events-auto"
                onclick={(e) => handleUse(e, ctx.name)}
              >
                Set active
              </Button>
            </div>
          {/if}
        </div>
      {/each}
    </div>
    {/if}
  {/if}
</PageLayout>

{#if selectedCtx}
  <ContextSheet
    context={selectedCtx}
    isActive={selectedCtx.name === $activeContext}
    bind:open={sheetOpen}
  />
{/if}
