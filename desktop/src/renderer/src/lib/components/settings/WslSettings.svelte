<script lang="ts">
import { onMount } from "svelte"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import { wslSupported } from "$lib/ipc/commands.js"
import {
  showWslWorkspaces,
  updateDesktopSettings,
  wslDevsyPath,
  wslDistribution,
} from "$lib/stores/settings.js"

let supported = $state(false)

onMount(() => {
  wslSupported()
    .then((value) => (supported = value === true))
    .catch(() => {})
})
</script>

{#if supported}
  <section id="wsl" aria-labelledby="wsl-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
    <h2 id="wsl-heading" class="text-lg font-semibold">WSL2 (experimental)</h2>
    <div class="mt-4 space-y-6">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <Label>Show WSL2 workspaces</Label>
          <p class="text-xs text-muted-foreground">List workspaces created by the Devsy CLI inside WSL2, with their status. The list is read-only, and reading it starts WSL if it is not running.</p>
        </div>
        <Switch aria-label="Show WSL2 workspaces"
          checked={$showWslWorkspaces}
          onCheckedChange={(v) => updateDesktopSettings({ showWslWorkspaces: v })}
        />
      </div>

      {#if $showWslWorkspaces}
        <div class="space-y-2">
          <Label for="setting-wsl-distribution">Distribution</Label>
          <p class="text-xs text-muted-foreground">Leave empty to use the default WSL distribution.</p>
          <Input id="setting-wsl-distribution"
            value={$wslDistribution}
            placeholder="Ubuntu"
            onchange={(e) => updateDesktopSettings({ wslDistribution: e.currentTarget.value })}
          />
        </div>
        <div class="space-y-2">
          <Label for="setting-wsl-devsy-path">Devsy path in WSL</Label>
          <p class="text-xs text-muted-foreground">Leave empty to find devsy on the PATH of a login shell.</p>
          <Input id="setting-wsl-devsy-path"
            value={$wslDevsyPath}
            placeholder="/usr/local/bin/devsy"
            onchange={(e) => updateDesktopSettings({ wslDevsyPath: e.currentTarget.value })}
          />
        </div>
      {/if}
    </div>
  </section>
{/if}
