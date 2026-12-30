import { get } from "svelte/store"
import { beforeEach, describe, expect, it, vi } from "vitest"

const latestHooks = vi.fn()
vi.mock("$lib/ipc/commands.js", () => ({
  workspaceLogLatestHooks: (...args: unknown[]) => latestHooks(...args),
}))
vi.mock("./workspaces.js", async () => {
  const { writable } = await import("svelte/store")
  return { workspaces: writable([]) }
})

import type { Workspace } from "$lib/types/index.js"
import {
  checkWorkspaceHealth,
  recordHookFailure,
  resetWorkspaceHealth,
  setupFailures,
} from "./workspace-health.js"
import { workspaces } from "./workspaces.js"

const failure = { runId: "r1", invocationId: "i1", hook: "postCreateCommand" }

function workspace(patch: Partial<Workspace> = {}): Workspace {
  return {
    id: "ml",
    uid: "u1",
    context: "default",
    status: "Running",
    ...patch,
  } as Workspace
}

function setWorkspaces(list: Workspace[]) {
  ;(workspaces as unknown as { set: (v: Workspace[]) => void }).set(list)
}

describe("workspace health", () => {
  beforeEach(() => {
    latestHooks.mockReset()
    resetWorkspaceHealth()
    setWorkspaces([workspace()])
  })

  it("reports a failed setup command for a running workspace", async () => {
    latestHooks.mockResolvedValue({ settled: true, failure })
    await checkWorkspaceHealth(workspace())
    expect(get(setupFailures)).toEqual({ ml: failure })
  })

  it("asks once while the answer is fresh", async () => {
    latestHooks.mockResolvedValue({ settled: true })
    await checkWorkspaceHealth(workspace(), 1_000)
    await checkWorkspaceHealth(workspace(), 2_000)
    expect(latestHooks).toHaveBeenCalledTimes(1)
  })

  it("does not ask about a stopped workspace", async () => {
    await checkWorkspaceHealth(workspace({ status: "Stopped" }))
    expect(latestHooks).not.toHaveBeenCalled()
  })

  it("drops a failure when the workspace stops or is recreated", () => {
    recordHookFailure(workspace(), failure)
    expect(get(setupFailures)).toEqual({ ml: failure })
    setWorkspaces([workspace({ status: "Stopped" })])
    expect(get(setupFailures)).toEqual({})
    setWorkspaces([workspace({ uid: "u2" })])
    expect(get(setupFailures)).toEqual({})
  })

  it("shows the listed failure until a check says otherwise", async () => {
    const listed = workspace({ setupFailure: failure })
    setWorkspaces([listed])
    expect(get(setupFailures)).toEqual({ ml: failure })
    latestHooks.mockResolvedValue({ settled: true })
    await checkWorkspaceHealth(listed)
    expect(get(setupFailures)).toEqual({})
  })

  it("keeps the last answer when the check fails", async () => {
    recordHookFailure(workspace(), failure)
    latestHooks.mockRejectedValue(new Error("offline"))
    await checkWorkspaceHealth(workspace(), Date.now() + 120_000)
    expect(get(setupFailures)).toEqual({ ml: failure })
  })
})
