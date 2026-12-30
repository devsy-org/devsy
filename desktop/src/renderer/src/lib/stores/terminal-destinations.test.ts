import { get } from "svelte/store"
import { beforeEach, describe, expect, it } from "vitest"
import { mockInvoke, resetTauriMocks } from "$lib/__mocks__/tauri.js"
import {
  activeContext,
  contextsLoadError,
  contextsLoading,
} from "./contexts.js"
import {
  launchTerminal,
  terminalDestinations,
} from "./terminal-destinations.js"
import { renameTerminal, terminals } from "./terminals.js"
import {
  workspaceJobs,
  workspaces,
  workspacesLoadError,
  workspacesLoading,
} from "./workspaces.js"

const running = {
  id: "repo-01",
  status: "Running",
  displayName: "Docs editor",
  context: "default",
  provider: { name: "docker" },
}

beforeEach(() => {
  resetTauriMocks()
  terminals.set([])
  activeContext.set("default")
  contextsLoading.set(false)
  contextsLoadError.set(undefined)
  workspacesLoading.set(false)
  workspacesLoadError.set(undefined)
  workspaceJobs.set({})
  workspaces.set([running])
})

describe("terminal destinations", () => {
  it("only offers confirmed running workspaces in the active context", () => {
    workspaces.set([
      running,
      { ...running, id: "other", context: "staging" },
      { ...running, id: "unknown", context: undefined },
      { ...running, id: "stale", statusError: "offline" },
      { ...running, id: "stopped", status: "Stopped" },
      { ...running, id: "deleting" },
    ])
    workspaceJobs.set({
      deleting: {
        commandId: "delete",
        activity: "deleting",
        state: "reconciling",
        phase: "refresh",
      },
    })
    expect(get(terminalDestinations).destinations).toEqual([
      {
        id: "repo-01",
        context: "default",
        label: "Docs editor",
        provider: "docker",
      },
    ])
  })

  it.each([
    "context change",
    "status failure",
    "list failure",
    "context failure",
    "loading",
  ])(
    "refuses a previously offered workspace after %s but keeps the local action",
    async (change) => {
      const [destination] = get(terminalDestinations).destinations
      if (change === "context change") activeContext.set("staging")
      if (change === "status failure")
        workspaces.set([{ ...running, statusError: "offline" }])
      if (change === "list failure") workspacesLoadError.set("offline")
      if (change === "context failure") contextsLoadError.set("offline")
      if (change === "loading") workspacesLoading.set(true)
      expect(get(terminalDestinations).destinations).toEqual([])
      await expect(launchTerminal(destination)).resolves.toBeUndefined()
      expect(mockInvoke).not.toHaveBeenCalled()
      mockInvoke.mockResolvedValue("local-id")
      await expect(launchTerminal()).resolves.toBe("local-id")
      expect(get(terminals)).toEqual([
        { id: "local-id", label: "Shell 1", type: "shell" },
      ])
    },
  )

  it("launches one pending session by stable ID and preserves its destination after renaming", async () => {
    const [destination] = get(terminalDestinations).destinations
    const connection = Promise.withResolvers<string>()
    mockInvoke.mockReturnValue(connection.promise)
    const opening = launchTerminal(destination)
    await expect(launchTerminal(destination)).resolves.toBeUndefined()
    await expect(launchTerminal()).resolves.toBeUndefined()
    expect(mockInvoke).toHaveBeenCalledExactlyOnceWith("terminal_create_ssh", {
      workspaceId: "repo-01",
      context: "default",
      cols: 80,
      rows: 24,
    })
    connection.resolve("terminal-id")
    await expect(opening).resolves.toBe("terminal-id")
    renameTerminal("terminal-id", "Scratch")
    expect(get(terminals)).toEqual([
      {
        id: "terminal-id",
        label: "Scratch",
        type: "ssh",
        workspaceId: "repo-01",
        destination,
      },
    ])
  })
})
