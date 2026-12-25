<script lang="ts">
import { Bot } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import type { LaunchableAgent } from "$lib/utils/agents.js"

let {
  agents,
  disabled = false,
  onOpen,
  compareSource = "",
}: {
  compareSource?: string
  agents: LaunchableAgent[]
  disabled?: boolean
  onOpen: (agent: LaunchableAgent) => void
} = $props()
</script>

<section aria-label="Coding agents" class="space-y-3 rounded-lg border bg-card p-4">
  <h2 class="flex items-center gap-2 text-sm font-medium">
    <Bot class="h-4 w-4 text-muted-foreground" aria-hidden="true" />
    Coding agents
  </h2>
  <ul class="space-y-3">
    {#each agents as agent (agent.id)}
      <li class="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <p class="min-w-0 text-xs text-muted-foreground">{agent.signIn}</p>
        <Button size="sm" class="shrink-0" {disabled} onclick={() => onOpen(agent)}>
          Open {agent.name}
        </Button>
      </li>
    {/each}
  </ul>
  {#if compareSource}
    <p class="border-t pt-3 text-xs text-muted-foreground">
      Not sure which agent does this best?
      <a class="font-medium text-foreground underline underline-offset-2" href="#/compare?source={encodeURIComponent(compareSource)}">Give several the same task and compare</a>
    </p>
  {/if}
</section>
