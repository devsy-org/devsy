<script lang="ts">
import { untrack } from "svelte"
import { Info } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { Separator } from "$lib/components/ui/separator/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import * as Alert from "$lib/components/ui/alert/index.js"
import * as Sheet from "$lib/components/ui/sheet/index.js"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import {
  contextOptions as fetchContextOptions,
  contextSetOptions,
  contextDelete,
} from "$lib/ipc/commands.js"
import {
  parseContextOptions,
  CONTEXT_OPTION_KEYS,
} from "$lib/stores/settings.js"
import type { ContextOptions } from "$lib/stores/settings.js"
import { refreshContexts } from "$lib/stores/contexts.js"
import { toasts } from "$lib/stores/toasts.js"
import { Skeleton } from "$lib/components/ui/skeleton/index.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { Context } from "$lib/types/index.js"

let {
  context,
  isActive = false,
  open = $bindable(false),
}: {
  context: Context
  isActive: boolean
  open: boolean
} = $props()

let opts = $state<ContextOptions>({
  telemetry: true,
  agentUrl: "",
  dotfilesUrl: "",
  dotfilesScript: "",
  dockerCredentialForwarding: true,
  githubCliCredentialForwarding: false,
  gitCredentialForwarding: true,
  gitSshSignatureForwarding: true,
  sshAgentForwarding: true,
  sshAddPrivateKeys: true,
  sshStrictHostKeyChecking: false,
  sshTunnelMode: false,
  gpgAgentForwarding: false,
  agentInjectTimeout: "20",
  registryCache: "",
  exitAfterTimeout: true,
  sshConfigPath: "",
  sshConfigIncludePath: "",
})

let initialOpts = $state<ContextOptions>({
  telemetry: true,
  agentUrl: "",
  dotfilesUrl: "",
  dotfilesScript: "",
  dockerCredentialForwarding: true,
  githubCliCredentialForwarding: false,
  gitCredentialForwarding: true,
  gitSshSignatureForwarding: true,
  sshAgentForwarding: true,
  sshAddPrivateKeys: true,
  sshStrictHostKeyChecking: false,
  sshTunnelMode: false,
  gpgAgentForwarding: false,
  agentInjectTimeout: "20",
  registryCache: "",
  exitAfterTimeout: true,
  sshConfigPath: "",
  sshConfigIncludePath: "",
})

let isDirty = $derived.by(() => {
  return (Object.keys(opts) as (keyof ContextOptions)[]).some(
    (k) => opts[k] !== initialOpts[k],
  )
})

let loading = $state(true)
let saving = $state(false)
let deleting = $state(false)
let confirmDeleteOpen = $state(false)

async function handleDelete() {
  deleting = true
  // Capture before awaits: refreshContexts() can null out the reactive
  // `context` prop once this context is removed from the store.
  const name = context.name
  try {
    await contextDelete(name)
    await refreshContexts()
    toasts.success(`Context "${name}" deleted`)
    open = false
  } catch (err) {
    toasts.error(`Failed to delete context: ${extractErrorMessage(err)}`)
  } finally {
    deleting = false
  }
}

let contextName = $derived(context.name)

async function loadOptions(name: string, isCurrent: () => boolean) {
  loading = true
  opts = parseContextOptions({})
  initialOpts = { ...opts }
  try {
    const raw = await fetchContextOptions(name)
    if (!isCurrent()) return
    opts = parseContextOptions(raw)
    initialOpts = { ...opts }
  } catch (err) {
    if (isCurrent())
      toasts.error(
        `Failed to load context options: ${extractErrorMessage(err)}`,
      )
  } finally {
    if (isCurrent()) loading = false
  }
}

$effect(() => {
  const name = contextName
  if (!open) return
  let current = true
  untrack(() => {
    void loadOptions(name, () => current)
  })
  return () => {
    current = false
  }
})

function toggleOption(key: keyof ContextOptions) {
  ;(opts as unknown as Record<string, string | boolean>)[key] = !opts[key]
}

async function handleSaveAll() {
  saving = true
  try {
    const changes: string[] = []
    for (const key of Object.keys(opts) as (keyof ContextOptions)[]) {
      if (opts[key] !== initialOpts[key]) {
        const cliKey = CONTEXT_OPTION_KEYS[key]
        changes.push(`${cliKey}=${String(opts[key])}`)
      }
    }
    if (changes.length > 0) {
      await contextSetOptions(changes, context.name)
      initialOpts = { ...opts }
      toasts.success("Options saved")
    }
  } catch (err) {
    toasts.error(`Failed to save: ${extractErrorMessage(err)}`)
  } finally {
    saving = false
  }
}
</script>

<Sheet.Root bind:open>
  <Sheet.ResizableContent>
    <Sheet.Header class="p-6">
      <Sheet.Title class="flex items-center gap-2">
        {context.name}
        {#if isActive}
          <span class={badgeVariants({ variant: "default" })}>active</span>
        {/if}
      </Sheet.Title>
      <Sheet.Description>Configure context options for {context.name}</Sheet.Description>
    </Sheet.Header>

    <div class="flex-1 overflow-y-auto space-y-5 px-6 pb-6">
      {#if loading}
        <div class="space-y-5">
          <!-- General section -->
          <div class="space-y-4">
            <Skeleton class="h-4 w-24" />
            {#each Array(3) as _}
              <div class="flex items-center justify-between">
                <div class="space-y-1.5">
                  <Skeleton class="h-4 w-36" />
                  <Skeleton class="h-3 w-48" />
                </div>
                <Skeleton class="h-5 w-10 rounded-full" />
              </div>
            {/each}
            <div class="space-y-1.5">
              <Skeleton class="h-4 w-32" />
              <Skeleton class="h-3 w-48" />
              <Skeleton class="h-9 w-full" />
            </div>
          </div>

          <Skeleton class="h-px w-full" />

          <!-- Dotfiles section -->
          <div class="space-y-4">
            <Skeleton class="h-4 w-24" />
            <div class="space-y-1.5">
              <Skeleton class="h-4 w-28" />
              <Skeleton class="h-3 w-48" />
              <Skeleton class="h-9 w-full" />
            </div>
            <div class="space-y-1.5">
              <Skeleton class="h-4 w-32" />
              <Skeleton class="h-3 w-48" />
              <Skeleton class="h-9 w-full" />
            </div>
          </div>

          <Skeleton class="h-px w-full" />

          <!-- SSH section -->
          <div class="space-y-4">
            <Skeleton class="h-4 w-16" />
            {#each Array(3) as _}
              <div class="flex items-center justify-between">
                <div class="space-y-1.5">
                  <Skeleton class="h-4 w-36" />
                  <Skeleton class="h-3 w-48" />
                </div>
                <Skeleton class="h-5 w-10 rounded-full" />
              </div>
            {/each}
          </div>
        </div>
      {:else}
        {#if !isActive}
          <Alert.Root>
            <Info class="size-4" />
            <Alert.AlertTitle>Inactive context</Alert.AlertTitle>
            <Alert.AlertDescription>
              Changes are saved to this context but only take effect when it is the active context.
            </Alert.AlertDescription>
          </Alert.Root>
        {/if}

        <!-- General -->
        <div class="space-y-4">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wider">General</h3>

          <div class="space-y-1.5">
            <Label>Agent URL</Label>
            <p class="text-xs text-muted-foreground">Custom agent endpoint URL</p>
            <Input
              value={opts.agentUrl}
              placeholder="Leave empty for default"
              oninput={(e) => (opts.agentUrl = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>

          <div class="space-y-1.5">
            <Label>Agent Inject Timeout</Label>
            <p class="text-xs text-muted-foreground">Seconds to wait for agent injection</p>
            <Input
              value={opts.agentInjectTimeout}
              placeholder="20"
              oninput={(e) => (opts.agentInjectTimeout = e.currentTarget.value)}
              disabled={saving}
              class="h-9 max-w-24"
            />
          </div>

          <div class="space-y-1.5">
            <Label>Registry Cache</Label>
            <p class="text-xs text-muted-foreground">Registry mirror or cache URL</p>
            <Input
              value={opts.registryCache}
              placeholder="Leave empty for default"
              oninput={(e) => (opts.registryCache = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>Exit After Timeout</Label>
              <p class="text-xs text-muted-foreground">Shut down workspace after inactivity timeout</p>
            </div>
            <Switch aria-label="Exit After Timeout" checked={opts.exitAfterTimeout} onCheckedChange={() => toggleOption("exitAfterTimeout")} disabled={saving || loading} />
          </div>
        </div>

        <Separator />

        <!-- Dotfiles -->
        <div class="space-y-4">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wider">Dotfiles</h3>

          <div class="space-y-1.5">
            <Label>Repository</Label>
            <p class="text-xs text-muted-foreground">Git repository URL for dotfiles to apply in workspaces</p>
            <Input
              value={opts.dotfilesUrl}
              placeholder="https://github.com/user/dotfiles"
              oninput={(e) => (opts.dotfilesUrl = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>

          <div class="space-y-1.5">
            <Label>Install Script</Label>
            <p class="text-xs text-muted-foreground">Script to run after cloning dotfiles repository</p>
            <Input
              value={opts.dotfilesScript}
              placeholder="install.sh"
              oninput={(e) => (opts.dotfilesScript = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>
        </div>

        <Separator />

        <!-- SSH -->
        <div class="space-y-4">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wider">SSH</h3>

          <div class="flex items-center justify-between">
            <div>
              <Label>SSH Agent Forwarding</Label>
              <p class="text-xs text-muted-foreground">Forward SSH agent to workspaces</p>
            </div>
            <Switch aria-label="SSH Agent Forwarding" checked={opts.sshAgentForwarding} onCheckedChange={() => toggleOption("sshAgentForwarding")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>SSH Add Private Keys</Label>
              <p class="text-xs text-muted-foreground">Automatically add private SSH keys to agent</p>
            </div>
            <Switch aria-label="SSH Add Private Keys" checked={opts.sshAddPrivateKeys} onCheckedChange={() => toggleOption("sshAddPrivateKeys")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>Strict Host Key Checking</Label>
              <p class="text-xs text-muted-foreground">Enable strict SSH host key verification</p>
            </div>
            <Switch aria-label="Strict Host Key Checking" checked={opts.sshStrictHostKeyChecking} onCheckedChange={() => toggleOption("sshStrictHostKeyChecking")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>SSH Tunnel Mode</Label>
              <p class="text-xs text-muted-foreground">Use local TCP tunnel instead of ProxyCommand for VS Code compatibility</p>
            </div>
            <Switch aria-label="SSH Tunnel Mode" checked={opts.sshTunnelMode} onCheckedChange={() => toggleOption("sshTunnelMode")} disabled={saving || loading} />
          </div>

          <div class="space-y-1.5">
            <Label>SSH Config Path</Label>
            <p class="text-xs text-muted-foreground">Path to SSH config file</p>
            <Input
              value={opts.sshConfigPath}
              placeholder="~/.ssh/config"
              oninput={(e) => (opts.sshConfigPath = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>

          <div class="space-y-1.5">
            <Label>SSH Config Include Path</Label>
            <p class="text-xs text-muted-foreground">Path for SSH config includes</p>
            <Input
              value={opts.sshConfigIncludePath}
              placeholder="~/.ssh/devsy_config"
              oninput={(e) => (opts.sshConfigIncludePath = e.currentTarget.value)}
              disabled={saving}
              class="h-9"
            />
          </div>
        </div>

        <Separator />

        <!-- Credential Forwarding -->
        <div class="space-y-4">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wider">Credential Forwarding</h3>

          <div class="flex items-center justify-between">
            <div>
              <Label>Docker Credentials</Label>
              <p class="text-xs text-muted-foreground">Forward Docker credentials to workspaces</p>
            </div>
            <Switch aria-label="Docker Credentials" checked={opts.dockerCredentialForwarding} onCheckedChange={() => toggleOption("dockerCredentialForwarding")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>Git Credentials</Label>
              <p class="text-xs text-muted-foreground">Forward Git credential helper to workspaces</p>
            </div>
            <Switch aria-label="Git Credentials" checked={opts.gitCredentialForwarding} onCheckedChange={() => toggleOption("gitCredentialForwarding")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between gap-4">
            <div class="min-w-0">
              <Label for="github-cli-credentials">GitHub CLI Credentials</Label>
              <p id="github-cli-credentials-description" class="text-xs text-muted-foreground">Let workspaces use active host accounts on all GitHub hosts. Reconnect to apply.</p>
            </div>
            <Switch aria-label="GitHub CLI Credentials" id="github-cli-credentials" aria-describedby="github-cli-credentials-description" checked={opts.githubCliCredentialForwarding} onCheckedChange={() => toggleOption("githubCliCredentialForwarding")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>Git SSH Signature</Label>
              <p class="text-xs text-muted-foreground">Forward Git SSH signature to workspaces</p>
            </div>
            <Switch aria-label="Git SSH Signature" checked={opts.gitSshSignatureForwarding} onCheckedChange={() => toggleOption("gitSshSignatureForwarding")} disabled={saving || loading} />
          </div>

          <div class="flex items-center justify-between">
            <div>
              <Label>GPG Agent</Label>
              <p class="text-xs text-muted-foreground">Forward GPG agent to workspaces</p>
            </div>
            <Switch aria-label="GPG Agent" checked={opts.gpgAgentForwarding} onCheckedChange={() => toggleOption("gpgAgentForwarding")} disabled={saving || loading} />
          </div>
        </div>

        {#if !isActive}
          <Separator />
          <div class="space-y-2">
            <h3 class="text-sm font-semibold text-destructive uppercase tracking-wider">Danger Zone</h3>
            <Button variant="destructive" class="w-full" disabled={deleting} onclick={() => confirmDeleteOpen = true}>
              {deleting ? "Deleting..." : `Delete Context "${context.name}"`}
            </Button>
          </div>
        {/if}
      {/if}
    </div>

    {#if isDirty}
      <Sheet.Footer class="p-6">
        <div class="flex items-center gap-2">
          <Button onclick={handleSaveAll} disabled={saving} size="sm">
            {saving ? "Saving..." : "Save"}
          </Button>
          <Button variant="outline" size="sm" onclick={() => { opts = { ...initialOpts } }}>
            Reset
          </Button>
          <span class="text-xs text-muted-foreground">Unsaved changes</span>
        </div>
      </Sheet.Footer>
    {/if}
  </Sheet.ResizableContent>
</Sheet.Root>

<ConfirmDialog
  bind:open={confirmDeleteOpen}
  title="Delete context"
  description="This will permanently delete context '{context.name}'. This action cannot be undone."
  confirmLabel="Delete"
  loading={deleting}
  onconfirm={handleDelete}
/>
