<script lang="ts">
import { onMount } from "svelte"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import { imageCatalog, loadImageCatalog } from "$lib/stores/imageCatalog.js"

let { selected = $bindable([]) }: { selected: string[] } = $props()

onMount(() => {
  if ($imageCatalog.images.length === 0) void loadImageCatalog()
})

function toggle(id: string, checked: boolean) {
  selected = checked
    ? [...selected, id]
    : selected.filter((other) => other !== id)
}
</script>

{#if $imageCatalog.agents.length > 0}
  <fieldset class="space-y-1.5">
    <legend class="text-sm font-medium">Coding agents (optional)</legend>
    <p class="text-xs text-muted-foreground">
      Installed in the workspace as dev container features. You sign in to each
      agent inside the workspace.
    </p>
    {#each $imageCatalog.agents as agent (agent.id)}
      <label
        class="flex cursor-pointer items-start gap-3 rounded-lg border p-2.5 transition-colors hover:bg-accent/50"
      >
        <input
          type="checkbox"
          class="mt-1 h-4 w-4 shrink-0 accent-primary"
          checked={selected.includes(agent.id)}
          onchange={(e) => toggle(agent.id, e.currentTarget.checked)}
        />
        <span class="min-w-0 flex-1">
          <span class="flex items-center gap-2">
            <span class="text-sm font-medium">{agent.name}</span>
            <span
              class={badgeVariants({
                variant: agent.publisher === "official" ? "secondary" : "outline",
              })}
            >
              {agent.publisher === "official" ? "Official" : "Community"}
            </span>
          </span>
          {#if agent.description}
            <span class="block text-xs text-muted-foreground">{agent.description}</span>
          {/if}
          <span class="block text-xs text-muted-foreground">Feature by {agent.maintainer}</span>
        </span>
      </label>
    {/each}
  </fieldset>
{/if}
