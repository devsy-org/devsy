<script lang="ts">
import type { Workspace } from "$lib/types/index.js"
import { agentTasks, latestAgentTasks } from "$lib/stores/agent-tasks.js"
import { type AgentTask, needsReview } from "$shared/agent-tasks.js"
import { Box, Plug, Server } from "@lucide/svelte"
import LoadError from "$lib/components/LoadError.svelte"
import { goto } from "$lib/router.js"
import { Button } from "$lib/components/ui/button/index.js"
import {
  workspacesLoadError,
  workspacesLoading,
} from "$lib/stores/workspaces.js"
import {
  comparisons,
  refreshComparisons,
  userWorkspaces as workspaces,
  comparisonsReady,
} from "$lib/stores/comparisons.js"
import {
  providers,
  providersLoadError,
  providersLoading,
} from "$lib/stores/providers.js"
import { machines, machinesLoading } from "$lib/stores/machines.js"
import { Skeleton } from "$lib/components/ui/skeleton/index.js"
import { activeContext } from "$lib/stores/contexts.js"
import { onMount } from "svelte"
import WorkspaceOperation from "$lib/components/workspace/WorkspaceOperation.svelte"
import WorkspaceSignals from "$lib/components/workspace/WorkspaceSignals.svelte"
import { workspaceStop } from "$lib/ipc/commands.js"
import { setupFailures } from "$lib/stores/workspace-health.js"
import { type Comparison, comparisonNeedsReview } from "$shared/compare.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { workspaceLabel } from "$lib/utils/workspaceLabel.js"

let loading = $derived(
  $workspacesLoading ||
    $providersLoading ||
    $machinesLoading ||
    !$comparisonsReady,
)

let runningWorkspaces = $derived(
  $workspaces.filter((ws) => ws.status?.toLowerCase() === "running"),
)
let failedWorkspaces = $derived(
  $workspaces.filter((ws) => ws.status?.toLowerCase() === "failed"),
)
let runningMachines = $derived(
  $machines.filter((m) => m.status?.toLowerCase() === "running"),
)

const SOON_MS = 24 * 60 * 60 * 1000

interface Attention {
  key: string
  title: string
  detail: string
  href: string
  tone: "bad" | "warn"
}

function comparisonAttention(comparison: Comparison): Attention[] {
  const href = `/compare/${comparison.name}`
  const waiting = comparison.candidates.filter((c) => c.state === "waiting")
  if (waiting.length > 0)
    return [
      {
        key: `compare-wait-${comparison.name}`,
        title: comparison.name,
        detail: `${waiting[0].id} is waiting for your answer`,
        href,
        tone: "warn",
      },
    ]
  if (!comparisonNeedsReview(comparison)) return []
  return [
    {
      key: `compare-${comparison.name}`,
      title: comparison.name,
      detail: "Agents finished. Review the results and keep one",
      href,
      tone: "warn",
    },
  ]
}

function taskAttention(
  ws: Workspace,
  task: AgentTask | undefined,
): Attention[] {
  if (!task || task.discarded) return []
  let detail = ""
  if (task.status === "waiting")
    detail = `The agent needs an answer: ${task.question ?? task.name}`
  else if (task.status === "failed" || task.status === "no_login")
    detail = `The background task ${task.name} did not finish`
  else if (needsReview(task))
    detail = `The agent finished ${task.name}; review its changes`
  if (!detail) return []
  return [
    {
      key: `task-${ws.id}`,
      title: workspaceLabel(ws),
      detail,
      href: `/workspaces/${ws.id}`,
      tone: task.status === "failed" ? "bad" : "warn",
    },
  ]
}

function expiryAttention(ws: Workspace): Attention[] {
  if (!ws.expiresAt) return []
  if (new Date(ws.expiresAt).getTime() - Date.now() >= SOON_MS) return []
  return [
    {
      key: `expiry-${ws.id}`,
      title: workspaceLabel(ws),
      detail:
        ws.onExpiry === "delete" && !ws.imported
          ? "Will be deleted within a day"
          : "Will be stopped within a day",
      href: `/workspaces/${ws.id}`,
      tone: "warn",
    },
  ]
}

let attention = $derived.by(() => {
  const items: Attention[] = []
  for (const ws of $workspaces) {
    const href = `/workspaces/${ws.id}`
    const title = workspaceLabel(ws)
    if (ws.status?.toLowerCase() === "failed")
      items.push({
        key: `failed-${ws.id}`,
        title,
        detail: "The last start failed",
        href,
        tone: "bad",
      })
    items.push(...taskAttention(ws, $latestAgentTasks[ws.id]))
    const setup = $setupFailures[ws.id]
    if (setup)
      items.push({
        key: `setup-${ws.id}`,
        title,
        detail: `${setup.hook} failed, so setup did not finish`,
        href,
        tone: "warn",
      })
    items.push(...expiryAttention(ws))
  }
  return [...items, ...$comparisons.flatMap(comparisonAttention)]
})

onMount(() => {
  void refreshComparisons()
})

let needsProvider = $derived(
  !($providersLoadError && $providers.length === 0) &&
    !$providers.some((p) => p.state?.initialized === true),
)

const stats = $derived([
  {
    label: "Workspaces",
    count: $workspaces.length,
    href: "/workspaces",
    icon: Box,
    sub:
      runningWorkspaces.length > 0
        ? `${runningWorkspaces.length} running`
        : undefined,
    alert:
      failedWorkspaces.length > 0
        ? `${failedWorkspaces.length} failed`
        : undefined,
  },
  {
    label: "Providers",
    count: $providers.length,
    href: "/providers",
    icon: Plug,
    sub: undefined as string | undefined,
  },
  {
    label: "Machines",
    count: $machines.length,
    href: "/machines",
    icon: Server,
    sub:
      runningMachines.length > 0
        ? `${runningMachines.length} running`
        : undefined,
  },
])

async function quickStop(wsId: string) {
  try {
    await workspaceStop(wsId)
    toasts.success(`Stopping ${wsId}...`)
  } catch (err) {
    toasts.error(`Failed to stop: ${extractErrorMessage(err)}`)
  }
}
</script>

<div class="space-y-6">
  <div>
    <h1 class="text-2xl font-bold">Dashboard</h1>
    {#if $activeContext}
      <p class="mt-1 text-sm text-muted-foreground">
        Context: <span class="font-medium">{$activeContext}</span>
      </p>
    {/if}
  </div>

  {#if $workspacesLoadError}
    <LoadError title="Could not load workspaces" message={$workspacesLoadError} />
  {/if}
  {#if $providersLoadError}
    <LoadError title="Could not load providers" message={$providersLoadError} />
  {/if}

  {#if loading}
    <div class="grid gap-4 sm:grid-cols-3">
      {#each Array(3) as _}
        <div class="rounded-lg border bg-card p-6 shadow-sm">
          <div class="flex items-center justify-between">
            <Skeleton class="h-9 w-16" />
            <Skeleton class="h-5 w-5 rounded" />
          </div>
          <Skeleton class="mt-2 h-4 w-24" />
        </div>
      {/each}
    </div>
    <div class="flex gap-2">
      <Skeleton class="h-9 w-36 rounded-md" />
      <Skeleton class="h-9 w-32 rounded-md" />
    </div>
  {:else}
    <div class="grid gap-4 sm:grid-cols-3">
      {#each stats as stat (stat.label)}
        {@const Icon = stat.icon}
        <button
          type="button"
          class="rounded-lg border bg-card p-6 text-left text-card-foreground shadow-sm transition-colors hover:bg-accent/50"
          onclick={() => goto(stat.href)}
        >
          <div class="flex items-center justify-between">
            <div class="text-3xl font-bold tabular-nums">{stat.count}</div>
            <Icon class="h-5 w-5 text-muted-foreground" />
          </div>
          <div class="mt-1 text-sm text-muted-foreground">{stat.label}</div>
          {#if stat.sub}
            <div class="mt-1 text-xs text-green-700 dark:text-green-400">{stat.sub}</div>
          {/if}
          {#if stat.alert}
            <div class="mt-1 text-xs text-destructive">{stat.alert}</div>
          {/if}
        </button>
      {/each}
    </div>

    {#if needsProvider}
      <div class="rounded-lg border bg-card p-6 shadow-sm">
        <h2 class="text-lg font-semibold">
          {$providers.length === 0 ? "Add a provider to get started" : "Finish setting up a provider"}
        </h2>
        <p class="mt-1 max-w-prose text-sm text-muted-foreground">
          A provider is where your workspaces run, such as Docker on this computer, a remote machine or a cloud account. You need one before you can create a workspace.
        </p>
        <Button class="mt-4" onclick={() => goto($providers.length === 0 ? "/providers/add" : "/providers")}>
          {$providers.length === 0 ? "Add Provider" : "Open Providers"}
        </Button>
      </div>
    {:else}
      <div class="flex gap-2">
        <Button onclick={() => goto("/workspaces?create=true")}>New Workspace</Button>
        <Button variant="outline" onclick={() => goto("/providers/add")}>Add Provider</Button>
      </div>
    {/if}

    {#if attention.length > 0}
      <section aria-labelledby="dashboard-attention" class="space-y-3">
        <h2 id="dashboard-attention" class="text-lg font-semibold">Needs attention</h2>
        <ul class="divide-y rounded-lg border bg-card">
          {#each attention as item (item.key)}
            <li>
              <a
                href="#{item.href}"
                data-slot="dashboard-attention-item"
                class="flex items-center gap-3 px-4 py-3 text-sm outline-none transition-colors hover:bg-muted/40 focus-visible:ring-[3px] focus-visible:ring-ring/50"
              >
                <span class="size-2 shrink-0 rounded-full {item.tone === 'bad' ? 'bg-destructive' : 'bg-amber-500'}" aria-hidden="true"></span>
                <span class="min-w-0 font-medium [overflow-wrap:anywhere]">{item.title}</span>
                <span class="min-w-0 text-muted-foreground">{item.detail}</span>
              </a>
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    {#if runningWorkspaces.length > 0}
      <div class="space-y-3">
        <h2 class="text-lg font-semibold">Active Workspaces</h2>
        <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {#each runningWorkspaces as ws (ws.id)}
            <div class="rounded-lg border bg-card p-4 shadow-sm">
              <div class="flex items-start justify-between gap-2">
                <button
                  class="min-w-0 truncate font-medium hover:underline text-left"
                  onclick={() => goto(`/workspaces/${ws.id}`)}
                >
                  {workspaceLabel(ws)}
                </button>
                <div class="flex shrink-0 gap-1">
                  <Button variant="outline" size="sm" onclick={() => goto(`/workspaces/${ws.id}`)}>
                    Open
                  </Button>
                  <Button variant="ghost" size="sm" onclick={() => quickStop(ws.id)}>
                    Stop
                  </Button>
                </div>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-2">
                {#if ws.provider?.name}
                  <span class="text-xs text-muted-foreground">{ws.provider.name}</span>
                {/if}
                <WorkspaceOperation id={ws.id} status={ws.status} />
                <WorkspaceSignals workspace={ws} />
              </div>
            </div>
          {/each}
        </div>
      </div>
    {/if}
  {/if}
</div>
