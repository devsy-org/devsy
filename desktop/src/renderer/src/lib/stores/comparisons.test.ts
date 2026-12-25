import { get } from "svelte/store"
import { beforeEach, describe, expect, it, vi } from "vitest"

const list = vi.fn()
vi.mock("$lib/ipc/commands.js", () => ({
  compareList: (...args: unknown[]) => list(...args),
}))
vi.mock("./workspaces.js", async () => {
  const { writable } = await import("svelte/store")
  return { workspaces: writable([]) }
})

import type { Workspace } from "$lib/types/index.js"
import {
  candidateWorkspaces,
  comparisons,
  refreshComparisons,
  userWorkspaces,
} from "./comparisons.js"
import { workspaces } from "./workspaces.js"

const running = {
  name: "tax",
  created: "2026-01-01T00:00:00Z",
  options: { task: "t", agents: [], tries: 1, source: "/repo" },
  candidates: [
    {
      id: "a",
      agent: "a",
      try: 1,
      state: "running",
      workspace: "cmp-tax-a-x1",
    },
    { id: "b", agent: "b", try: 1, state: "pending" },
  ],
}

describe("comparisons store", () => {
  beforeEach(() => {
    list.mockReset()
    comparisons.set([])
    ;(workspaces as unknown as { set: (v: Workspace[]) => void }).set([
      { id: "web-app" },
      { id: "cmp-tax-a-x1" },
      { id: "cmp-looks-like-one" },
    ] as Workspace[])
  })

  it("keeps a comparison's own workspaces out of the user's list", async () => {
    list.mockResolvedValue([running])
    await refreshComparisons()
    expect(get(candidateWorkspaces)).toEqual({ "cmp-tax-a-x1": "tax" })
    expect(get(userWorkspaces).map((ws) => ws.id)).toEqual([
      "web-app",
      "cmp-looks-like-one",
    ])
  })

  it("keeps the last list when a refresh fails", async () => {
    list.mockResolvedValue([running])
    await refreshComparisons()
    list.mockRejectedValue(new Error("offline"))
    await refreshComparisons()
    expect(get(comparisons)).toHaveLength(1)
  })
})
