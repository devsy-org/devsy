<script lang="ts">
import { AlertTriangle, Bot, Clock } from "@lucide/svelte"
import { clock } from "$lib/stores/clock.js"
import StateBadge from "$lib/components/compare/StateBadge.svelte"
import { agentTasks, latestAgentTasks } from "$lib/stores/agent-tasks.js"
import { imageCatalog } from "$lib/stores/imageCatalog.js"
import {
  checkWorkspaceHealth,
  setupFailures,
} from "$lib/stores/workspace-health.js"
import type { Workspace } from "$lib/types/index.js"
import { installedAgents } from "$lib/utils/agents.js"
import { timeUntil } from "$lib/utils/time.js"
import { needsReview, presentAgentTask } from "$shared/agent-tasks.js"

let { workspace }: { workspace: Workspace } = $props()

let agents = $derived(
  installedAgents(workspace.devContainerFeatures, $imageCatalog.agents),
)
let expiry = $derived(
  workspace.expiresAt
    ? `${workspace.onExpiry === "delete" && !workspace.imported ? "Deletes" : "Stops"} ${timeUntil(workspace.expiresAt, $clock)}`
    : "",
)
let task = $derived(
  $agentTasks.context === workspace.context
    ? $latestAgentTasks[workspace.id]
    : undefined,
)
let taskSignal = $derived.by(() => {
  if (!task || task.discarded) return undefined
  if (task.status === "stopped") return undefined
  if (task.status === "done" && !needsReview(task)) return undefined
  const shown = presentAgentTask(task)
  return {
    label: `Task: ${shown.label.toLowerCase()}`,
    tone: shown.tone,
  }
})
let setupFailure = $derived($setupFailures[workspace.id])

$effect(() => {
  void checkWorkspaceHealth(workspace)
})
</script>

{#if setupFailure}
  <span
    data-slot="workspace-setup-signal"
    class="inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-800 dark:text-amber-300"
    title="{setupFailure.hook} failed"
  >
    <AlertTriangle class="size-3" aria-hidden="true" />
    Setup failed
  </span>
{/if}

{#if taskSignal}
  <StateBadge label={taskSignal.label} tone={taskSignal.tone} slot="workspace-task-signal" />
{/if}

{#if agents.length > 0}
  <span
    data-slot="workspace-agents-signal"
    class="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium text-muted-foreground"
    title={agents.map((agent) => agent.name).join(", ")}
  >
    <Bot class="size-3" aria-hidden="true" />
    {agents.length === 1 ? agents[0].name : `${agents.length} agents`}
  </span>
{/if}
{#if expiry}
  <span
    data-slot="workspace-expiry-signal"
    class="inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-800 dark:text-amber-300"
  >
    <Clock class="size-3" aria-hidden="true" />
    {expiry}
  </span>
{/if}
