import { derived, writable } from "svelte/store"
import { agentTaskList } from "$lib/ipc/commands.js"
import { onAgentTasksChanged } from "$lib/ipc/events.js"
import type { UnlistenFn } from "$lib/ipc/types.js"
import { type AgentTaskList, latestTasks } from "$shared/agent-tasks.js"

export const agentTasks = writable<AgentTaskList>({ tasks: [] })

export const latestAgentTasks = derived(agentTasks, ($list) =>
  latestTasks($list.tasks),
)

let unlisten: UnlistenFn | null = null

export async function initAgentTasks(): Promise<void> {
  try {
    unlisten = await onAgentTasksChanged((list) => agentTasks.set(list))
    const list = await agentTaskList()
    if (list) agentTasks.set(list)
  } catch {
    return
  }
}

export function destroyAgentTasks(): void {
  unlisten?.()
  unlisten = null
}
