<script lang="ts">
import { Boxes, CircleCheck, CircleX, Copy, RefreshCw } from "@lucide/svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import * as Table from "$lib/components/ui/table/index.js"
import { poolSessions } from "$lib/ipc/commands.js"
import { poolStatusByRequest } from "$lib/ipc/pools.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import {
  type PoolList,
  type PoolSession,
  validPoolName,
  validRequestId,
} from "$shared/pools.js"

const PAGE_SIZE = 50
let name = $state("")
let pool = $state("")
let loading = $state(false)
let error = $state("")
let list = $state.raw<PoolList>()
let refreshed = $state("")
let search = $state("")
let limit = $state(PAGE_SIZE)
let requestId = $state("")
let lookupLoading = $state(false)
let lookupError = $state("")
let lookupResult = $state.raw<PoolSession>()
let lookupGeneration = 0
let target = $derived(name.trim())
let invalid = $derived(target !== "" && !validPoolName(target))
let matches = $derived.by(() => {
  const rows = list?.sessions ?? []
  const query = search.trim().toLowerCase()
  if (!query) return rows
  return rows.filter(
    (row) =>
      row.id.includes(query) ||
      row.state.includes(query) ||
      row.end_reason?.includes(query),
  )
})

async function load(next: string) {
  if (loading || !validPoolName(next)) return
  if (next !== pool) {
    requestId = ""
    list = undefined
    search = ""
    limit = PAGE_SIZE
  }
  pool = next
  lookupGeneration++
  lookupResult = undefined
  lookupError = ""
  error = ""
  loading = true
  try {
    list = await poolSessions(pool)
    refreshed = new Date().toLocaleTimeString()
  } catch (err) {
    list = undefined
    error = extractErrorMessage(err)
  } finally {
    loading = false
  }
}

async function lookup() {
  if (
    lookupLoading ||
    loading ||
    target !== pool ||
    !validRequestId(requestId) ||
    !validPoolName(pool)
  )
    return
  const generation = ++lookupGeneration
  lookupResult = undefined
  lookupError = ""
  lookupLoading = true
  try {
    const result = await poolStatusByRequest(pool, requestId)
    if (generation === lookupGeneration) lookupResult = result
  } catch (err) {
    if (generation === lookupGeneration) lookupError = extractErrorMessage(err)
  } finally {
    lookupLoading = false
  }
}

async function copyId(id: string) {
  try {
    await navigator.clipboard.writeText(id)
    toasts.success("Session ID copied")
  } catch {
    toasts.error("Could not copy the session ID")
  }
}
</script>

<div class="mx-auto w-full max-w-5xl space-y-6">
  <div class="space-y-1">
    <div class="flex items-center gap-3">
      <h1 class="text-2xl font-bold">Pools</h1>
      <span class={badgeVariants({ variant: "outline" })}>Experimental</span>
    </div>
    <p class="text-sm text-muted-foreground">Inspect sessions in a pool running on this computer.</p>
  </div>
  <form class="space-y-2" onsubmit={(event) => { event.preventDefault(); void load(target) }}>
    <label for="pool-name" class="text-sm font-medium">Pool name</label>
    <div class="flex max-w-lg gap-2">
      <Input id="pool-name" bind:value={name} aria-invalid={invalid} disabled={loading} placeholder="my-agents" spellcheck={false} />
      <Button type="submit" disabled={loading || !target || invalid}>
        {#if loading}
          <RefreshCw class="animate-spin" /> Loading…
        {:else if target === pool && list}
          <RefreshCw /> Refresh
        {:else}
          Show sessions
        {/if}
      </Button>
    </div>
    {#if invalid}
      <p role="alert" class="text-sm text-destructive">Use up to 32 lowercase letters or digits, with dashes only between them.</p>
    {/if}
  </form>
  {#if error}
    <LoadError title="Could not load {pool}. Check that the pool is running as your user." message={error} onRetry={() => load(pool)} />
  {:else if list && target === pool}
    <section class="space-y-3" aria-busy={loading}>
      <form class="space-y-2 rounded-lg border p-3" onsubmit={(event) => { event.preventDefault(); void lookup() }}>
        <label for="request-id" class="text-sm font-medium">Find by exact request ID</label>
        <div class="flex flex-wrap gap-2">
          <Input id="request-id" class="sm:max-w-sm" value={requestId} oninput={(event) => { requestId = event.currentTarget.value; lookupGeneration++; lookupResult = undefined; lookupError = "" }} spellcheck={false} />
          <Button type="submit" disabled={lookupLoading || loading || !validRequestId(requestId)}> {lookupLoading ? "Looking up…" : "Find session"} </Button>
        </div>
        {#if requestId && !validRequestId(requestId)}<p role="alert" class="text-sm text-destructive">Enter a request ID of up to 256 bytes without control characters.</p>{/if}
        {#if lookupError}<p role="alert" class="text-sm text-destructive">Could not find session: {lookupError}</p>{/if}
        {#if lookupResult}
          <div class="space-y-1 text-sm" role="status">
            <div class="flex items-center gap-1"><code class="break-all">{lookupResult.id}</code><Button type="button" size="icon-xs" variant="ghost" aria-label="Copy session ID {lookupResult.id}" onclick={() => lookupResult && copyId(lookupResult.id)}><Copy /></Button></div>
            <p>State: {lookupResult.state} · Submitted: {formatTimestamp(lookupResult.created)}</p>
            <p>Exit: {lookupResult.exit_code ?? "—"}{lookupResult.end_reason ? ` · ${lookupResult.end_reason}` : ""}</p>
          </div>
        {/if}
      </form>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="space-y-1">
          <h2 class="text-base font-semibold break-all">{pool}</h2>
          <p role="status" class="text-xs text-muted-foreground">
            {list.sessions.length} {list.sessions.length === 1 ? "session" : "sessions"} · Updated {refreshed}
          </p>
        </div>
        {#if list.sessions.length}
          <Input class="sm:max-w-xs" type="search" aria-label="Search sessions" placeholder="Search ID, state or end reason" value={search} oninput={(event) => { search = event.currentTarget.value; limit = PAGE_SIZE }} />
        {/if}
      </div>
      {#if list.truncated}
        <p role="status" class="text-sm text-muted-foreground">The pool returned a partial list. Search covers only these sessions.</p>
      {/if}
      {#if !list.sessions.length}
        <p class="rounded-lg border py-12 text-center text-sm text-muted-foreground">No sessions yet.</p>
      {:else if !matches.length}
        <div class="flex items-center justify-center gap-3 py-12 text-sm">
          No sessions match your search.
          <Button variant="outline" onclick={() => (search = "")}>Clear search</Button>
        </div>
      {:else}
        <div class="rounded-lg border">
          <Table.Root aria-label="Pool sessions">
            <Table.Header>
              <Table.Row>
                <Table.Head>Session</Table.Head>
                <Table.Head>State</Table.Head>
                <Table.Head>Outcome</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {#each matches.slice(0, limit) as row (row.id)}
                <Table.Row>
                  <Table.Cell class="whitespace-normal">
                    <div class="flex items-center gap-1">
                      <code class="select-text break-all text-xs font-medium">{row.id}</code>
                      <Button size="icon-xs" variant="ghost" aria-label="Copy session ID {row.id}" title="Copy session ID" onclick={() => copyId(row.id)}><Copy /></Button>
                    </div>
                    <span class="text-xs text-muted-foreground">Created {formatTimestamp(row.created)}</span>
                  </Table.Cell>
                  <Table.Cell><span class={badgeVariants({ variant: "secondary" })}>{row.state}</span></Table.Cell>
                  <Table.Cell>
                    <div class="flex items-center gap-1.5">
                      {#if row.exit_code === 0}
                        <CircleCheck class="size-4 text-emerald-600 dark:text-emerald-400" />
                      {:else if row.exit_code !== undefined}
                        <CircleX class="size-4 text-destructive" />
                      {/if}
                      {row.end_reason ?? "—"}
                      {#if row.exit_code !== undefined}<span class="text-xs text-muted-foreground">Exit {row.exit_code}</span>{/if}
                    </div>
                  </Table.Cell>
                </Table.Row>
              {/each}
            </Table.Body>
          </Table.Root>
        </div>
        {#if matches.length > limit}
          <Button variant="outline" onclick={() => (limit += PAGE_SIZE)}>Show more sessions ({matches.length - limit})</Button>
        {/if}
      {/if}
    </section>
  {:else if !loading}
    <div class="flex flex-col items-center gap-2 rounded-lg border border-dashed px-6 py-12 text-center">
      <Boxes class="mb-1 size-8 text-muted-foreground" />
      <h2 class="font-medium">Find your pool</h2>
      <p class="text-sm text-muted-foreground">Use <code>metadata.name</code> from the file you started with <code>devsy pool up</code>.</p>
    </div>
  {/if}
</div>
