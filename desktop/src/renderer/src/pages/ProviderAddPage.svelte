<script lang="ts">
import { goto } from "$lib/router.js"
import ProviderWizard from "$lib/components/provider/ProviderWizard.svelte"

let wizardOpen = $state(true)
let destination = "/providers"

function handleComplete() {
  goto(destination)
}

function handleCreateWorkspace(provider: string) {
  destination = `/workspaces?create=true&provider=${encodeURIComponent(provider)}`
  goto(destination)
}

$effect(() => {
  if (!wizardOpen) {
    goto(destination)
  }
})
</script>

<ProviderWizard bind:open={wizardOpen} oncomplete={handleComplete} oncreateworkspace={handleCreateWorkspace} />
