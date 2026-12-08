<script lang="ts">
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { Textarea } from "$lib/components/ui/textarea/index.js"
import { gatewayGrant, gatewayPickPublicKey } from "$lib/ipc/gateway.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type {
  GatewayGrant,
  GatewayKeyPick,
  GatewayKeySource,
  GatewayWorkspaceRef,
} from "$shared/gateway.js"
import { validateContainerUser } from "./gateway-state.js"

let {
  workspace,
  onGranted,
}: {
  workspace: GatewayWorkspaceRef
  onGranted: (grant: GatewayGrant) => void
} = $props()

let label = $state("")
let keyText = $state("")
let picked = $state<GatewayKeyPick | null>(null)
let user = $state("")
let submitting = $state(false)
let picking = $state(false)
// Errors that belong to this grant show here, next to the values that caused them.
let grantError = $state("")

let userError = $derived(
  user.trim() === "" ? null : validateContainerUser(user),
)
let privateKeyPasted = $derived(/PRIVATE KEY/.test(keyText))
let hasKey = $derived(picked !== null || keyText.trim() !== "")
let canSubmit = $derived(
  !submitting &&
    label.trim() !== "" &&
    hasKey &&
    !userError &&
    !(picked === null && privateKeyPasted),
)

async function pickFile() {
  picking = true
  try {
    const result = await gatewayPickPublicKey()
    if (result) {
      picked = { pickToken: result.pickToken, fileName: result.fileName }
      keyText = ""
    }
  } catch (err) {
    toasts.error(`Failed to choose a key file: ${extractErrorMessage(err)}`)
  } finally {
    picking = false
  }
}

async function submit() {
  if (!canSubmit) return
  const key: GatewayKeySource = picked
    ? { kind: "file", pickToken: picked.pickToken }
    : { kind: "text", text: keyText.trim() }
  submitting = true
  grantError = ""
  try {
    const grant = await gatewayGrant({
      ...workspace,
      label: label.trim(),
      key,
      user: user.trim() === "" ? undefined : user.trim(),
    })
    // The fields are disabled while submitting, so nothing typed is lost here.
    // The key text is not kept once the CLI has it.
    keyText = ""
    picked = null
    label = ""
    onGranted(grant)
  } catch (err) {
    const message = extractErrorMessage(err)
    grantError = message
    // A grant-specific failure belongs next to the form, not in a toast.
    if ((err as { grantSpecific?: boolean }).grantSpecific !== true) {
      toasts.error(`Failed to add key access: ${message}`)
    }
  } finally {
    submitting = false
  }
}
</script>

<form
  class="space-y-3 rounded-lg border p-3"
  aria-label="Add key access"
  onsubmit={(e) => {
    e.preventDefault()
    void submit()
  }}
>
  <h4 class="text-sm font-medium">Add key access</h4>
  <p class="text-xs text-muted-foreground">
    Paste a public key or choose a .pub file. Never use a private key. Adding a key does not turn on remote access.
  </p>

  <div class="space-y-1.5">
    <Label for="gateway-grant-label">Key name</Label>
    <Input id="gateway-grant-label" bind:value={label} placeholder="workstation" autocomplete="off" disabled={submitting} />
  </div>

  <div class="space-y-1.5">
    <Label for="gateway-grant-key">Public key</Label>
    {#if picked}
      <div class="flex flex-wrap items-center gap-2 text-sm">
        <span>File: <code class="font-mono">{picked.fileName}</code></span>
        <Button type="button" variant="ghost" size="sm" onclick={() => (picked = null)} disabled={submitting}>Clear file</Button>
      </div>
    {:else}
      <Textarea
        id="gateway-grant-key"
        bind:value={keyText}
        rows={3}
        spellcheck={false}
        autocomplete="off"
        placeholder="ssh-ed25519 AAAA... name"
        aria-invalid={privateKeyPasted ? "true" : undefined}
        class="font-mono text-xs"
        disabled={submitting}
      />
      <Button type="button" variant="outline" size="sm" onclick={pickFile} disabled={picking || submitting}>
        {picking ? "Choosing..." : "Choose key file"}
      </Button>
    {/if}
    {#if privateKeyPasted && !picked}
      <p role="alert" class="text-xs text-destructive">This looks like a private key. Paste the public key (.pub) only. Nothing was sent.</p>
    {/if}
  </div>

  <div class="space-y-1.5">
    <Label for="gateway-grant-user">Container user</Label>
    <Input
      id="gateway-grant-user"
      bind:value={user}
      placeholder="Workspace default non-root user"
      autocomplete="off"
      aria-invalid={userError ? "true" : undefined}
      aria-describedby="gateway-grant-user-hint"
      disabled={submitting}
    />
    <p id="gateway-grant-user-hint" class="text-xs text-muted-foreground">
      An existing non-root user in the container. root and 0 are not allowed.
    </p>
    {#if userError}
      <p class="text-xs text-destructive" data-testid="gateway-user-invalid">{userError}</p>
    {/if}
  </div>

  {#if grantError}
    <p role="alert" class="select-text text-sm text-destructive [overflow-wrap:anywhere]" data-testid="gateway-grant-error">{grantError}</p>
  {/if}

  <Button type="submit" size="sm" disabled={!canSubmit}>
    {submitting ? "Adding..." : "Add key access"}
  </Button>
</form>
