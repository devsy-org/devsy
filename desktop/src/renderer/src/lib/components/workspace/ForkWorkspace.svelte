<script lang="ts">
import * as Dialog from "$lib/components/ui/dialog/index.js"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { invoke } from "$lib/ipc/bridge.js"
import { openDirectoryDialog } from "$lib/ipc/commands.js"
import { activeContext } from "$lib/stores/contexts.js"
import { providers } from "$lib/stores/providers.js"
import { goto } from "$lib/router.js"

interface Review {
  source: string
  uid: string
  context: string
  revision: number
  commit: string
}
let {
  open = $bindable(false),
  source,
  running,
}: { open?: boolean; source: string; running: boolean } = $props()
let review = $state<Review>()
let id = $state("")
let parent = $state("")
let provider = $state("")
let error = $state("")
let busy = $state(false)
let created = $state("")
let valid = $derived(/^[a-z0-9-]{1,48}$/.test(id) && id !== source)
let current = $derived(
  review &&
    review.source === source &&
    review.context === ($activeContext || "default") &&
    running,
)
let generation = 0
$effect(() => {
  void [open, source, $activeContext]
  generation++
  review = undefined
  created = ""
  error = ""
})

async function inspect() {
  review = undefined
  error = ""
  busy = true
  const attempt = generation
  try {
    const result = await invoke<Review>("workspace_fork_review", { source })
    if (attempt === generation) review = result
  } catch (e) {
    if (attempt === generation)
      error = e instanceof Error ? e.message : String(e)
  } finally {
    busy = false
  }
}
async function chooseParent() {
  const selected = await openDirectoryDialog()
  if (selected) parent = selected
}
async function fork() {
  if (!review || !current || !valid || !parent || !provider) return
  const request = { ...review, id, parent, provider }
  review = undefined
  busy = true
  error = ""
  try {
    const attempt = generation
    const result = await invoke<string>("workspace_fork", request)
    if (attempt === generation) created = result
  } catch (e) {
    error = e instanceof Error ? e.message : String(e)
  } finally {
    busy = false
  }
}
function openWorkspace() {
  open = false
  goto(`/workspaces/${encodeURIComponent(created)}`)
}
</script>

<Dialog.Root bind:open>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>Fork workspace</Dialog.Title>
      <Dialog.Description>Create a separate workspace from a reviewed commit. Uncommitted changes are not copied.</Dialog.Description>
    </Dialog.Header>
    {#if created}
      <p>Workspace {created} was started.</p>
      <Dialog.Footer><Button onclick={openWorkspace}>Open workspace</Button></Dialog.Footer>
    {:else}
      <div class="space-y-4">
        <div class="space-y-2">
          <div class="flex items-center justify-between gap-3"><span class="text-sm font-medium">Source: {source}</span><Button variant="outline" size="sm" onclick={inspect} disabled={busy || !running}>Review HEAD</Button></div>
          {#if review && current}<p class="break-all rounded-md bg-muted p-3 font-mono text-xs" aria-label="Reviewed commit">{review.commit}</p>{:else}<p class="text-sm text-muted-foreground">Review the running workspace before forking.</p>{/if}
        </div>
        <div class="space-y-1"><label for="fork-id" class="text-sm font-medium">New workspace ID</label><Input id="fork-id" bind:value={id} placeholder="my-workspace-fork" />{#if id && !valid}<p class="text-sm text-destructive">Use a different ID with lowercase letters, numbers or dashes (48 characters maximum).</p>{/if}</div>
        <div class="space-y-1"><label for="fork-provider" class="text-sm font-medium">Target provider</label><select id="fork-provider" bind:value={provider} class="flex h-9 w-full rounded-md border bg-background px-3 text-sm"><option value="">Choose a provider</option>{#each $providers.filter((p) => p.state?.initialized) as item}<option value={item.name}>{item.name}</option>{/each}</select></div>
        <div class="space-y-2"><span class="text-sm font-medium">New checkout folder</span><div class="flex items-center gap-2"><Button variant="outline" size="sm" onclick={chooseParent} disabled={busy}>Choose parent directory</Button><span class="break-all text-sm">{parent || "No directory selected"}</span></div>{#if parent && valid}<p class="text-sm text-muted-foreground">A new folder named <span class="font-mono">{id}</span> will be created in this directory.</p>{/if}</div>
        {#if error}<p role="alert" class="break-words text-sm text-destructive">{error}</p>{/if}
      </div>
      <Dialog.Footer><Button variant="outline" onclick={() => (open = false)} disabled={busy}>Cancel</Button><Button onclick={fork} disabled={busy || !current || !valid || !parent || !provider}>{busy ? "Working…" : "Fork workspace"}</Button></Dialog.Footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>
