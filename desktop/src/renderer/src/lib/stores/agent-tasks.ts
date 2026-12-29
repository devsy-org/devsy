import { derived, get, writable } from "svelte/store"
import { agentTaskList, agentTaskRefresh } from "$lib/ipc/commands.js"
import { onAgentTasksChanged } from "$lib/ipc/events.js"
import type { UnlistenFn } from "$lib/ipc/types.js"
import { activeContext } from "$lib/stores/contexts.js"
import { type AgentTaskList, latestTasks } from "$shared/agent-tasks.js"

export const agentTasks = writable<AgentTaskList>({ tasks: [] })

export const latestAgentTasks = derived(agentTasks, ($list) =>
  latestTasks($list.tasks),
)

let unlisten: UnlistenFn | null = null
let revision = 0

function receive(list: AgentTaskList): void {
  revision++
  agentTasks.set(list)
}

async function loadTasks(refresh: boolean): Promise<void> {
  const context = get(activeContext)
  const before = revision
  try {
    if (!unlisten) unlisten = await onAgentTasksChanged(receive)
    if (refresh) await agentTaskRefresh()
    const list = await agentTaskList()
    const active = get(activeContext)
    if (
      before === revision &&
      list &&
      (!active || !list.context || list.context === active)
    )
      receive(list)
  } catch {
    const active = get(activeContext)
    if (before === revision && (!context || context === active))
      agentTasks.update((list) => ({
        context: active,
        tasks:
          list.context && list.context !== active
            ? []
            : list.tasks.map((task) => ({ ...task, stale: true })),
        refreshFailed: true,
      }))
  }
}

export async function retryAgentTasks(): Promise<void> {
  await loadTasks(true)
}

export async function initAgentTasks(): Promise<void> {
  await loadTasks(false)
}

export function destroyAgentTasks(): void {
  revision++
  unlisten?.()
  unlisten = null
}
