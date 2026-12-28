<script lang="ts">
import { RefreshCw } from "@lucide/svelte"
import { onMount } from "svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import * as Table from "$lib/components/ui/table/index.js"
import { wslWorkspacesList } from "$lib/ipc/commands.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { timeAgo } from "$lib/utils/time.js"
import type { WslSnapshot, WslWorkspace } from "$shared/wsl.js"

const REFRESH_INTERVAL_MS = 30_000

let { search = "" }: { search?: string } = $props()

let snapshot = $state<WslSnapshot>({ state: "off" })
let workspaces = $state<WslWorkspace[] | null>(null)
let refreshing = $state(false)

let filtered = $derived.by(() => {
  const q = search.toLowerCase()
  return (workspaces ?? []).filter((ws) =>
    [ws.id, ws.label, ws.source, ws.provider].some((value) =>
      value.toLowerCase().includes(q),
    ),
  )
})

async function refresh() {
  if (refreshing) return
  refreshing = true
  try {
    const next = await wslWorkspacesList()
    snapshot = next ?? { state: "off" }
  } catch (error) {
    snapshot = { state: "error", message: extractErrorMessage(error) }
  } finally {
    if (snapshot.state === "ok") workspaces = snapshot.workspaces
    refreshing = false
  }
}

onMount(() => {
  void refresh()
  const timer = setInterval(() => {
    if (snapshot.state !== "off" && !document.hidden) void refresh()
  }, REFRESH_INTERVAL_MS)
  return () => clearInterval(timer)
})
</script>

{#if snapshot.state !== "off"}
  <section aria-labelledby="wsl-workspaces-heading" class="space-y-3">
    <div class="flex items-center justify-between gap-3">
      <div>
        <h2 id="wsl-workspaces-heading" class="text-lg font-semibold">In WSL2 (experimental)</h2>
        <p class="text-xs text-muted-foreground">Read-only. Manage these workspaces with the Devsy CLI inside WSL2.</p>
      </div>
      <Button variant="ghost" size="icon" class="h-8 w-8" title="Refresh WSL2 workspaces" aria-label="Refresh WSL2 workspaces" disabled={refreshing} onclick={refresh}>
        <RefreshCw class="h-4 w-4 {refreshing ? 'animate-spin' : ''}" />
      </Button>
    </div>

    {#if snapshot.state === "error"}
      <LoadError title="Could not load WSL2 workspaces" message={snapshot.message} />
    {/if}

    {#if filtered.length > 0}
      <div class="rounded-md border">
        <Table.Root>
          <Table.Header>
            <Table.Row>
              <Table.Head>Name</Table.Head>
              <Table.Head>Runs on</Table.Head>
              <Table.Head>Status</Table.Head>
              <Table.Head>Last Used</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {#each filtered as ws (ws.id)}
              <Table.Row>
                <Table.Cell class="min-w-40 whitespace-normal font-medium [overflow-wrap:anywhere]">
                  {ws.label}
                  {#if ws.source}
                    <span class="block max-w-72 truncate text-xs font-normal text-muted-foreground" title={ws.source}>{ws.source}</span>
                  {/if}
                </Table.Cell>
                <Table.Cell class="whitespace-nowrap">{ws.provider}</Table.Cell>
                <Table.Cell class="whitespace-nowrap">{ws.status ?? "Unknown"}</Table.Cell>
                <Table.Cell class="text-sm text-muted-foreground">{timeAgo(ws.lastUsed)}</Table.Cell>
              </Table.Row>
            {/each}
          </Table.Body>
        </Table.Root>
      </div>
    {:else if snapshot.state === "ok"}
      <p class="text-sm text-muted-foreground">{search ? "No WSL2 workspaces match your search." : "No workspaces in WSL2 yet."}</p>
    {:else if workspaces === null && refreshing}
      <p class="text-sm text-muted-foreground">Reading workspaces from WSL2.</p>
    {/if}
  </section>
{/if}
