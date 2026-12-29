import { get } from "svelte/store"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/ipc/commands.js", () => ({
  agentTaskList: vi.fn(),
  agentTaskRefresh: vi.fn(),
  contextList: vi.fn(),
}))
vi.mock("$lib/ipc/events.js", () => ({
  onAgentTasksChanged: vi.fn(async () => () => {}),
  onContextsChanged: vi.fn(),
}))

import { agentTaskList, agentTaskRefresh } from "$lib/ipc/commands.js"
import { onAgentTasksChanged } from "$lib/ipc/events.js"
import { activeContext } from "$lib/stores/contexts.js"
import type { AgentTaskList } from "$shared/agent-tasks.js"
import {
  agentTasks,
  destroyAgentTasks,
  initAgentTasks,
  retryAgentTasks,
} from "./agent-tasks.js"

afterEach(() => {
  destroyAgentTasks()
  agentTasks.set({ tasks: [] })
  vi.clearAllMocks()
})

describe("agent task IPC failures", () => {
  it("warns when the initial list fails and recovers on retry", async () => {
    activeContext.set("default")
    vi.mocked(agentTaskList)
      .mockRejectedValueOnce(new Error("unavailable"))
      .mockResolvedValueOnce({ context: "default", tasks: [] })
    vi.mocked(agentTaskRefresh).mockResolvedValue()
    await initAgentTasks()
    expect(get(agentTasks)).toEqual({
      context: "default",
      tasks: [],
      refreshFailed: true,
    })
    await retryAgentTasks()
    expect(get(agentTasks)).toEqual({ context: "default", tasks: [] })
  })

  it("warns when the subscription fails and retries it", async () => {
    activeContext.set("default")
    vi.mocked(onAgentTasksChanged).mockRejectedValueOnce(
      new Error("unavailable"),
    )
    vi.mocked(agentTaskList).mockResolvedValueOnce({
      context: "default",
      tasks: [],
    })
    vi.mocked(agentTaskRefresh).mockResolvedValue()
    await initAgentTasks()
    expect(get(agentTasks).refreshFailed).toBe(true)
    await retryAgentTasks()
    expect(get(agentTasks)).toEqual({ context: "default", tasks: [] })
  })

  it("accepts a matching initial snapshot when the context loads during IPC", async () => {
    activeContext.set("")
    const pending = Promise.withResolvers<AgentTaskList>()
    vi.mocked(agentTaskList).mockReturnValue(pending.promise)
    const loading = initAgentTasks()
    await vi.waitFor(() => expect(agentTaskList).toHaveBeenCalled())
    activeContext.set("default")
    pending.resolve({ context: "default", tasks: [], refreshFailed: true })
    await loading
    expect(get(agentTasks)).toEqual({
      context: "default",
      tasks: [],
      refreshFailed: true,
    })
  })

  it("reports an initial failure when the active context loads first", async () => {
    activeContext.set("")
    const pending = Promise.withResolvers<AgentTaskList>()
    vi.mocked(agentTaskList).mockReturnValue(pending.promise)
    const loading = initAgentTasks()
    await vi.waitFor(() => expect(agentTaskList).toHaveBeenCalled())
    activeContext.set("default")
    pending.reject(new Error("unavailable"))
    await loading
    expect(get(agentTasks)).toEqual({
      context: "default",
      tasks: [],
      refreshFailed: true,
    })
  })

  it("ignores an initial failure after a context switch", async () => {
    activeContext.set("old")
    const pending = Promise.withResolvers<AgentTaskList>()
    vi.mocked(agentTaskList).mockReturnValue(pending.promise)
    const loading = initAgentTasks()
    await vi.waitFor(() => expect(agentTaskList).toHaveBeenCalled())
    activeContext.set("new")
    pending.reject(new Error("unavailable"))
    await loading
    expect(get(agentTasks)).toEqual({ tasks: [] })
  })
})
