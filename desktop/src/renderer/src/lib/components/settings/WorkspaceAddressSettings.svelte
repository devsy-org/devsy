<script lang="ts">
import { onMount } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import { addressesHttpsSet, addressesHttpsStatus } from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"

let enabled = $state(false)
let busy = $state(true)
let statusError = $state("")

async function refresh(): Promise<void> {
  busy = true
  try {
    enabled = (await addressesHttpsStatus()) === true
    statusError = ""
  } catch (error) {
    statusError = extractErrorMessage(error)
  }
  busy = false
}

async function change(value: boolean): Promise<void> {
  busy = true
  enabled = value
  try {
    await addressesHttpsSet(value)
    toasts.success(
      value
        ? "Workspace addresses now use HTTPS. Restart your browser if it is open."
        : "Workspace addresses now use HTTP.",
    )
  } catch (error) {
    toasts.error(`Failed to change HTTPS: ${extractErrorMessage(error)}`)
  }
  await refresh()
}

onMount(() => {
  void refresh()
})
</script>

<section id="workspace-addresses" aria-labelledby="workspace-addresses-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
  <h2 id="workspace-addresses-heading" class="text-lg font-semibold">Workspace addresses</h2>
  <div class="mt-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
    <div>
      <Label>Use HTTPS</Label>
      <p class="text-xs text-muted-foreground">Open workspaces at https://name.localhost. This computer is set to trust a certificate authority that Devsy creates for .localhost names only, and your system may ask you to confirm.</p>
    </div>
    <Switch aria-label="Use HTTPS for workspace addresses"
      checked={enabled}
      onCheckedChange={change}
      disabled={busy || statusError !== ""}
    />
  </div>
  {#if statusError}
    <div class="mt-3 flex flex-wrap items-center gap-3">
      <p class="text-xs text-muted-foreground">Could not check whether HTTPS is on: {statusError}</p>
      <Button variant="outline" size="sm" onclick={refresh} disabled={busy}>Retry</Button>
    </div>
  {/if}
</section>
