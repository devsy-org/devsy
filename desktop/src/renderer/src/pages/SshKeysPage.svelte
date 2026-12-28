<script lang="ts">
import PageLayout from "$lib/components/layout/PageLayout.svelte"
import { KeyRound, Copy, Plus, ShieldCheck, ShieldAlert } from "@lucide/svelte"
import { onMount, tick } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import * as Select from "$lib/components/ui/select/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import { ScrollArea } from "$lib/components/ui/scroll-area/index.js"
import CardSkeleton from "$lib/components/ui/skeleton/CardSkeleton.svelte"
import { sshKeyList, sshKeyGenerate } from "$lib/ipc/commands.js"
import { toasts } from "$lib/stores/toasts.js"
import type { SshKeyInfo } from "$lib/types/index.js"

let keys = $state<SshKeyInfo[]>([])
let loading = $state(true)
let loadError = $state("")
let nameInput: HTMLInputElement | null = $state(null)
let opener: HTMLElement | null = null

let showGenerate = $state(false)
let newKeyName = $state("")
let newKeyType = $state("ed25519")
let newKeyComment = $state("")
let generating = $state(false)
let generateError = $state("")

let copiedKey = $state<string | null>(null)

onMount(async () => {
  await loadKeys()
})

async function loadKeys() {
  loading = true
  loadError = ""
  try {
    keys = await sshKeyList()
  } catch (err) {
    loadError = err instanceof Error ? err.message : String(err)
  } finally {
    loading = false
  }
}

async function openGenerate() {
  opener = document.activeElement as HTMLElement | null
  showGenerate = true
  await tick()
  nameInput?.focus()
}

async function closeGenerate() {
  showGenerate = false
  generateError = ""
  await tick()
  if (opener?.isConnected) opener.focus()
}

async function handleGenerate(event: SubmitEvent) {
  event.preventDefault()
  if (generating) return
  if (!newKeyName.trim()) {
    generateError = "Key name is required"
    return
  }
  if (!/^[a-zA-Z0-9_-]+$/.test(newKeyName)) {
    generateError =
      "Name can only contain letters, numbers, hyphens, and underscores"
    return
  }

  generateError = ""
  generating = true
  try {
    const key = await sshKeyGenerate({
      name: newKeyName.trim(),
      keyType: newKeyType,
      comment: newKeyComment.trim() || undefined,
    })
    keys = [...keys, key].sort((a, b) => a.name.localeCompare(b.name))
    toasts.success(`Generated SSH key: ${key.name}`)
    newKeyName = ""
    newKeyComment = ""
    await closeGenerate()
  } catch (err) {
    generateError = err instanceof Error ? err.message : String(err)
  } finally {
    generating = false
  }
}

async function copyPublicKey(key: SshKeyInfo) {
  try {
    await navigator.clipboard.writeText(key.publicKey)
    copiedKey = key.name
    toasts.success(`Copied ${key.name} public key`)
    setTimeout(() => {
      if (copiedKey === key.name) copiedKey = null
    }, 2000)
  } catch {
    toasts.error("Failed to copy to clipboard")
  }
}
</script>

<PageLayout title="SSH keys" description="Keys in ~/.ssh on this computer.">
  {#snippet actions()}
    <Button aria-expanded={showGenerate} onclick={() => (showGenerate ? closeGenerate() : openGenerate())}>
      <Plus class="mr-2 h-4 w-4" />
      Generate key
    </Button>
  {/snippet}

  {#if showGenerate}
    <form class="rounded-lg border bg-card p-4 shadow-sm space-y-4" onsubmit={handleGenerate}>
      <h2 class="text-lg font-semibold">Generate new SSH key</h2>

      {#if generateError}
        <div class="rounded-md border border-destructive bg-destructive/10 p-3 text-sm text-destructive" role="alert">
          {generateError}
        </div>
      {/if}

      <div class="grid gap-4 sm:grid-cols-2">
        <div class="space-y-2">
          <Label for="ssh-key-name">Key name</Label>
          <Input
            id="ssh-key-name"
            bind:ref={nameInput}
            placeholder="e.g. devsy-aws"
            value={newKeyName}
            oninput={(e) => (newKeyName = e.currentTarget.value)}
          />
        </div>
        <div class="space-y-2">
          <Label for="ssh-key-type">Key type</Label>
          <Select.Root type="single" bind:value={newKeyType}>
            <Select.Trigger id="ssh-key-type" class="w-full">
              <span>
                {newKeyType === "ed25519" ? "Ed25519 (recommended)" : newKeyType === "rsa" ? "RSA (4096-bit)" : "ECDSA"}
              </span>
            </Select.Trigger>
            <Select.Content>
              <Select.Item value="ed25519" label="Ed25519 (recommended)" />
              <Select.Item value="rsa" label="RSA (4096-bit)" />
              <Select.Item value="ecdsa" label="ECDSA" />
            </Select.Content>
          </Select.Root>
        </div>
      </div>

      <div class="space-y-2">
        <Label for="ssh-key-comment">Comment (optional)</Label>
        <Input
          id="ssh-key-comment"
          placeholder="e.g. your-email@example.com"
          value={newKeyComment}
          oninput={(e) => (newKeyComment = e.currentTarget.value)}
        />
      </div>

      <div class="flex gap-2">
        <Button type="submit" disabled={generating}>
          {generating ? "Generating..." : "Generate"}
        </Button>
        <Button variant="outline" onclick={closeGenerate}>
          Cancel
        </Button>
      </div>
    </form>
  {/if}

  {#if loading}
    <div class="space-y-3" role="status">
      <span class="sr-only">Loading SSH keys</span>
      {#each Array(2) as _}
        <CardSkeleton />
      {/each}
    </div>
  {:else if loadError}
    <div class="space-y-3">
      <div class="rounded-md border border-destructive/40 bg-destructive/5 p-4" role="alert">
        <p class="text-sm font-medium">Could not load SSH keys</p>
        <p class="text-sm text-muted-foreground [overflow-wrap:anywhere]">{loadError}</p>
      </div>
      <Button variant="outline" onclick={loadKeys}>Retry</Button>
    </div>
  {:else if keys.length === 0}
    <div class="flex flex-col items-center justify-center gap-4 py-16 text-center">
      <KeyRound class="h-10 w-10 text-muted-foreground" />
      <p class="text-muted-foreground">No SSH keys found in ~/.ssh</p>
      <Button onclick={openGenerate}>Generate your first key</Button>
    </div>
  {:else}
    <ScrollArea class="rounded-md border">
      <div class="divide-y">
        {#each keys as key (key.name)}
          <div class="flex items-start gap-4 p-4 transition-colors hover:bg-accent/50">
            <KeyRound class="mt-1 h-5 w-5 shrink-0 text-muted-foreground" />
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="font-semibold">{key.name}</span>
                <span class={badgeVariants({ variant: "secondary" })}>{key.keyType}</span>
                {#if key.hasPassphrase}
                  <span class="inline-flex items-center gap-1 text-xs text-green-700 dark:text-green-400">
                    <ShieldCheck class="h-4 w-4" aria-hidden="true" />
                    Passphrase
                  </span>
                {:else}
                  <span class="inline-flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400">
                    <ShieldAlert class="h-4 w-4" aria-hidden="true" />
                    No passphrase
                  </span>
                {/if}
              </div>
              {#if key.comment}
                <p class="mt-0.5 text-sm text-muted-foreground">{key.comment}</p>
              {/if}
              {#if key.fingerprint}
                <p class="mt-1 text-xs font-mono text-muted-foreground truncate">
                  {key.fingerprint}
                </p>
              {/if}
              <p class="mt-1 text-xs text-muted-foreground truncate">{key.path}</p>
            </div>
            <Button
              variant="outline"
              size="sm"
              onclick={() => copyPublicKey(key)}
            >
              <Copy class="mr-1 h-3 w-3" />
              {copiedKey === key.name ? "Copied!" : "Copy public key"}
            </Button>
          </div>
        {/each}
      </div>
    </ScrollArea>

  {/if}
</PageLayout>
