<script lang="ts">
import * as ToggleGroup from "$lib/components/ui/toggle-group/index.js"
import * as Alert from "$lib/components/ui/alert/index.js"
import { providerProfiles } from "$lib/ipc/commands.js"
import type { MachineProfile, OnExpiry } from "$lib/types/index.js"

let {
  provider,
  machineProfile = $bindable(""),
  expiresAfter = $bindable(""),
  onExpiry = $bindable("stop"),
}: {
  provider: string
  machineProfile: string
  expiresAfter: string
  onExpiry: OnExpiry
} = $props()

const DEFAULT = "default"
const NEVER = "never"
const LIFETIMES = [
  { value: "1h", label: "1 hour" },
  { value: "8h", label: "8 hours" },
  { value: "24h", label: "1 day" },
  { value: "168h", label: "7 days" },
]

let profiles = $state<MachineProfile[]>([])
let chosen = $derived(
  profiles.find((profile) => profile.name === machineProfile),
)

$effect(() => {
  const name = provider
  let stale = false
  profiles = []
  if (!name) return
  providerProfiles(name)
    .then((found) => {
      if (stale) return
      profiles = found
      if (!found.some((profile) => profile.name === machineProfile)) {
        machineProfile = ""
      }
    })
    .catch((err) => {
      if (stale) return
      machineProfile = ""
      console.warn(`Machine profile lookup failed for ${name}:`, err)
    })
  return () => {
    stale = true
  }
})
</script>

{#if profiles.length > 0}
  <div class="space-y-1.5">
    <span id="workspace-machine-size" class="text-sm font-medium">Machine size</span>
    <ToggleGroup.Root
      type="single"
      variant="outline"
      value={machineProfile || DEFAULT}
      onValueChange={(v) => { if (v) machineProfile = v === DEFAULT ? "" : v }}
      aria-labelledby="workspace-machine-size"
      class="w-full flex-wrap"
    >
      <ToggleGroup.Item value={DEFAULT}>Default</ToggleGroup.Item>
      {#each profiles as profile (profile.name)}
        <ToggleGroup.Item value={profile.name}>{profile.name}</ToggleGroup.Item>
      {/each}
    </ToggleGroup.Root>
    {#if chosen?.description}
      <p class="text-xs text-muted-foreground">{chosen.description}</p>
    {/if}
  </div>
{/if}

<div class="space-y-1.5">
  <span id="workspace-expiry" class="text-sm font-medium">Expires after</span>
  <ToggleGroup.Root
    type="single"
    variant="outline"
    value={expiresAfter || NEVER}
    onValueChange={(v) => {
      if (!v) return
      expiresAfter = v === NEVER ? "" : v
      if (!expiresAfter) onExpiry = "stop"
    }}
    aria-labelledby="workspace-expiry"
    class="w-full"
  >
    <ToggleGroup.Item value={NEVER}>Never</ToggleGroup.Item>
    {#each LIFETIMES as lifetime (lifetime.value)}
      <ToggleGroup.Item value={lifetime.value}>{lifetime.label}</ToggleGroup.Item>
    {/each}
  </ToggleGroup.Root>
</div>

{#if expiresAfter}
  <div class="space-y-1.5">
    <span id="workspace-on-expiry" class="text-sm font-medium">When it expires</span>
    <ToggleGroup.Root
      type="single"
      variant="outline"
      value={onExpiry}
      onValueChange={(v) => { if (v) onExpiry = v as OnExpiry }}
      aria-labelledby="workspace-on-expiry"
      class="w-full"
    >
      <ToggleGroup.Item value="stop">Stop it</ToggleGroup.Item>
      <ToggleGroup.Item value="delete">Delete it</ToggleGroup.Item>
    </ToggleGroup.Root>
    <p class="text-xs text-muted-foreground">
      Devsy acts on this while the app is open, or when you run devsy workspace prune --expired.
    </p>
    {#if onExpiry === "delete"}
      <Alert.Root variant="destructive">
        <Alert.Description>
          Unsaved work in the workspace is lost when it is deleted. The app warns you first and lets you extend it.
        </Alert.Description>
      </Alert.Root>
    {/if}
  </div>
{/if}
