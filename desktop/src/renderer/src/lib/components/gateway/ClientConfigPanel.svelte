<script lang="ts">
import { onDestroy } from "svelte"
import { ClipboardCopy } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { gatewayConfig } from "$lib/ipc/gateway.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { GatewayClientConfig } from "$shared/gateway.js"

let { grantId, label }: { grantId: string; label: string } = $props()

let config = $state<GatewayClientConfig | null>(null)
let open = $state(false)
let loading = $state(false)
let error = $state("")
// Drops a reply that arrives after the panel closed or was re-opened.
let request = 0
onDestroy(() => {
  request += 1
})

async function toggle() {
  if (open) {
    open = false
    request += 1
    return
  }
  open = true
  loading = true
  error = ""
  const mine = ++request
  try {
    const value = await gatewayConfig({ grantId })
    if (mine !== request) return
    config = value
  } catch (err) {
    if (mine !== request) return
    error = extractErrorMessage(err)
    toasts.error(`Failed to load the SSH config: ${error}`)
  } finally {
    if (mine === request) loading = false
  }
}

const START_NOTE =
  "Connecting starts this workspace's existing container if it is stopped."

// The CLI note may already say this. Do not repeat it.
function noteFor(value: GatewayClientConfig): string {
  if (value.note && /existing container/i.test(value.note)) return value.note
  return value.note ? `${START_NOTE} ${value.note}` : START_NOTE
}

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toasts.success("Copied to clipboard")
  } catch {
    toasts.error("Failed to copy to clipboard")
  }
}
</script>

<div class="space-y-2">
  <Button
    type="button"
    variant="outline"
    size="sm"
    aria-expanded={open}
    aria-label="{open ? 'Hide' : 'Show'} SSH config for {label}"
    onclick={toggle}
  >
    {open ? "Hide SSH config" : "Show SSH config"}
  </Button>

  {#if open}
    <div class="space-y-3 rounded-lg bg-muted/50 p-3 text-sm" aria-live="polite" data-testid="gateway-client-config">
      {#if loading}
        <p class="text-muted-foreground">Loading...</p>
      {:else if error}
        <p role="alert" class="select-text text-destructive [overflow-wrap:anywhere]">{error}</p>
      {:else if config}
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <h5 class="font-medium">Add to ~/.ssh/config on the client</h5>
            <Button type="button" variant="ghost" size="icon-sm" onclick={() => copy(config?.sshConfig ?? "")}>
              <ClipboardCopy class="h-3.5 w-3.5" />
              <span class="sr-only">Copy SSH config</span>
            </Button>
          </div>
          <pre class="select-text overflow-x-auto whitespace-pre-wrap font-mono text-xs [overflow-wrap:anywhere]" data-testid="gateway-ssh-config">{config.sshConfig}</pre>
        </div>
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <h5 class="font-medium">Known hosts line</h5>
            <Button type="button" variant="ghost" size="icon-sm" onclick={() => copy(config?.knownHostsLine ?? "")}>
              <ClipboardCopy class="h-3.5 w-3.5" />
              <span class="sr-only">Copy known hosts line</span>
            </Button>
          </div>
          <p class="text-xs text-muted-foreground">Save it in the client file named in the config as UserKnownHostsFile.</p>
          <pre class="select-text overflow-x-auto whitespace-pre-wrap font-mono text-xs [overflow-wrap:anywhere]" data-testid="gateway-known-hosts">{config.knownHostsLine}</pre>
        </div>
        <dl class="text-xs">
          <dt class="text-muted-foreground">Host key fingerprint</dt>
          <dd class="select-text font-mono [overflow-wrap:anywhere]">{config.hostKeyFingerprint}</dd>
          <dt class="mt-1 text-muted-foreground">Client key fingerprint</dt>
          <dd class="select-text font-mono [overflow-wrap:anywhere]">{config.clientKeyFingerprint}</dd>
        </dl>
        <p class="text-xs text-muted-foreground">
          {noteFor(config)}
        </p>
      {/if}
    </div>
  {/if}
</div>
