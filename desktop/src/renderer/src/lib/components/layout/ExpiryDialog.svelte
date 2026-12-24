<script lang="ts">
import { onMount } from "svelte"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import { Button } from "$lib/components/ui/button/index.js"
import { expiryPrompts, expiryResolve } from "$lib/ipc/commands.js"
import { onExpiryPrompts } from "$lib/ipc/events.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { ExpiryChoice, ExpiryPrompt } from "$shared/expiry.js"

let prompts = $state<ExpiryPrompt[]>([])
let working = $state(false)
let prompt = $derived(prompts[0])
let time = $derived(prompt ? new Date(prompt.expiresAt).toLocaleString() : "")

onMount(() => {
  let unlisten: (() => void) | undefined
  let gone = false
  void onExpiryPrompts((next) => (prompts = next)).then((stop) => {
    if (gone) stop()
    else unlisten = stop
  })
  void expiryPrompts().then((next) => (prompts = next ?? []))
  return () => {
    gone = true
    unlisten?.()
  }
})

async function choose(choice: ExpiryChoice) {
  if (!prompt) return
  const id = prompt.workspaceId
  working = true
  try {
    await expiryResolve(id, choice)
    prompts = prompts.filter((other) => other.workspaceId !== id)
  } catch (error) {
    toasts.error(`Could not update ${id}: ${extractErrorMessage(error)}`)
  } finally {
    working = false
  }
}
</script>

<Dialog.Root
  open={!!prompt}
  onOpenChange={(open) => { if (!open) void choose("dismiss") }}
>
  <Dialog.Content>
    {#if prompt}
      <Dialog.Header>
        <Dialog.Title>
          {prompt.kind === "expiring"
            ? `${prompt.workspaceId} will be deleted soon`
            : `${prompt.workspaceId} has expired`}
        </Dialog.Title>
        <Dialog.Description>
          {#if prompt.kind === "expiring"}
            It is set to be deleted at {time}.
          {:else if prompt.kind === "open-session"}
            It was set to be deleted at {time}. It has an open session, so it was
            left running.
          {:else}
            It was set to be deleted at {time}. It was not deleted.
          {/if}
          Deleting it loses any unsaved work in the workspace.
        </Dialog.Description>
      </Dialog.Header>
      <Dialog.Footer>
        <Button variant="outline" disabled={working} onclick={() => choose("dismiss")}>
          {prompt.kind === "expiring" ? "OK" : "Not now"}
        </Button>
        {#if prompt.kind !== "expiring"}
          <Button variant="destructive" disabled={working} onclick={() => choose("delete")}>
            Delete workspace
          </Button>
        {/if}
        <Button disabled={working} onclick={() => choose("extend")}>Extend 1 day</Button>
      </Dialog.Footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>
