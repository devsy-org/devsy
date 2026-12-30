<script lang="ts">
import { Monitor, Terminal } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import {
  terminalDestinations,
  terminalLaunching,
} from "$lib/stores/terminal-destinations.js"
import type { WorkspaceDestination } from "$shared/terminal-destination.js"

let {
  onLaunch,
}: { onLaunch: (target?: WorkspaceDestination) => Promise<void> } = $props()
let query = $state("")
const results = $derived.by(() => {
  const { destinations } = $terminalDestinations
  const needle = query.trim().toLowerCase()
  if (!needle) return destinations
  const terms = needle.split(/\s+/)
  return destinations.filter(({ id, label, provider }) => {
    const description = `${label} ${id} ${provider ?? ""}`.toLowerCase()
    return terms.every((term) => description.includes(term))
  })
})

function submit(event: SubmitEvent) {
  event.preventDefault()
  if (query.trim() && results.length === 1) void onLaunch(results[0])
}
</script>

<section aria-label="Local">
  <Button variant="outline" class="w-full justify-start gap-3" onclick={() => onLaunch()} disabled={$terminalLaunching}>
    <Terminal /> Local shell
  </Button>
  <p class="mt-1.5 text-xs text-muted-foreground">Runs on this computer.</p>
</section>

<section class="flex min-h-0 flex-col gap-2 border-t pt-4" aria-label="Running workspaces">
  <h2 class="text-sm font-medium">Running workspaces</h2>
  <form onsubmit={submit}>
    <Input type="search" aria-label="Search running workspaces" placeholder="Filter by name, ID, or provider" bind:value={query} />
  </form>
  {#if results.length > 0}
    <ul class="min-h-0 max-h-72 space-y-1 overflow-y-auto px-1 py-1">
      {#each results as target (target.id)}
        <li>
          <Button variant="outline" class="h-auto w-full min-w-0 justify-start gap-3 py-2 text-left" onclick={() => onLaunch(target)} disabled={$terminalLaunching}>
            <Monitor class="shrink-0" />
            <span class="min-w-0 wrap-anywhere whitespace-normal">
              <span class="block">{target.label}</span>
              <span class="block text-xs text-muted-foreground">{#if target.label !== target.id}{target.id} · {/if}{target.provider ?? "Unknown provider"}</span>
            </span>
          </Button>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="rounded-lg bg-muted/50 p-3 text-sm text-muted-foreground" role="status">
      {#if $terminalDestinations.pending}
        Checking workspaces…
      {:else if $terminalDestinations.unavailable}
        Workspace status is unavailable. You can still open a local shell.
      {:else if $terminalDestinations.destinations.length === 0}
        No running workspaces are available in this context. Start one from Workspaces to connect here.
      {:else}
        No running workspaces match your search.
      {/if}
    </p>
  {/if}
</section>
