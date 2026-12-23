<script lang="ts">
import type { CatalogAgent } from "../lib/catalog-schema"
import { agentCommand } from "../lib/agent-command"

let { agent }: { agent: CatalogAgent } = $props()
let copied = $state(false)

async function copy() {
  try {
    await navigator.clipboard.writeText(agentCommand(agent))
    copied = true
    setTimeout(() => (copied = false), 1500)
  } catch {
    copied = false
  }
}
</script>

<article class="flex flex-col gap-2 rounded-lg border border-border bg-card p-4 text-card-foreground">
  <header class="flex items-center justify-between gap-2">
    <h3 class="font-semibold">{agent.name}</h3>
    <span class="rounded bg-secondary px-2 py-0.5 text-xs text-secondary-foreground">
      {agent.publisher === "official" ? "Official" : "Community"}
    </span>
  </header>
  {#if agent.description}
    <p class="text-sm text-muted-foreground">{agent.description}</p>
  {/if}
  <ul class="mt-auto space-y-1">
    {#each Object.keys(agent.features) as ref (ref)}
      <li><code class="block break-all rounded bg-muted px-2 py-1 text-xs">{ref}</code></li>
    {/each}
  </ul>
  <a href={agent.url} class="text-sm text-primary underline">Feature source by {agent.maintainer}</a>
  <button
    type="button"
    onclick={copy}
    class="rounded bg-primary px-3 py-1.5 text-sm text-primary-foreground hover:opacity-90"
  >
    {copied ? "Copied!" : "Copy devsy command"}
  </button>
</article>
