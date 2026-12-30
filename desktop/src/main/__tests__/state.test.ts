import { describe, expect, it, vi } from "vitest"
import type { Context, Machine, Provider, Workspace } from "../state.js"
import { DaemonState } from "../state.js"

function makeWorkspace(id: string, lastUsed: string): Workspace {
  return { id, lastUsed: lastUsed }
}

function makeProvider(name: string): Provider {
  return { name }
}

function makeMachine(id: string): Machine {
  return { id }
}

describe("DaemonState", () => {
  it("detects workspace changes", () => {
    const state = new DaemonState()
    const ws = [makeWorkspace("ws1", "2024-01-01")]
    expect(state.updateWorkspaces(ws)).toBe(true)
    expect(state.updateWorkspaces(ws)).toBe(false)
  })

  it("updates workspace status and notifies listeners only for changes", () => {
    const state = new DaemonState()
    const listener = vi.fn()
    const unsubscribe = state.onWorkspacesChange(listener)
    state.updateWorkspaces([makeWorkspace("ws1", "2024-01-01")])
    listener.mockClear()

    expect(state.updateWorkspaceStatus({ id: "ws1" }, "running")).toBe(true)
    expect(listener).toHaveBeenCalledTimes(1)
    expect(state.updateWorkspaceStatus({ id: "ws1" }, "running")).toBe(false)
    expect(listener).toHaveBeenCalledTimes(1)
    expect(state.updateWorkspaceStatus({ id: "missing" }, "running")).toBe(
      false,
    )
    unsubscribe()
    expect(state.updateWorkspaceStatus({ id: "ws1" }, "stopped")).toBe(true)
    expect(listener).toHaveBeenCalledTimes(1)
  })

  it("detects workspace removal", () => {
    const state = new DaemonState()
    expect(
      state.updateWorkspaces([
        makeWorkspace("ws1", "2024-01-01"),
        makeWorkspace("ws2", "2024-01-02"),
      ]),
    ).toBe(true)
    expect(state.updateWorkspaces([makeWorkspace("ws1", "2024-01-01")])).toBe(
      true,
    )
    expect(state.workspaceList()).toHaveLength(1)
  })

  it("preserves a cached workspace status when later updates omit it", () => {
    const state = new DaemonState()
    expect(
      state.updateWorkspaces([
        { id: "ws1", lastUsed: "2024-01-01", status: "Running" },
      ]),
    ).toBe(true)
    expect(
      state.updateWorkspaces([{ id: "ws1", lastUsed: "2024-01-02" }]),
    ).toBe(true)
    expect(state.workspaceList()[0].status).toBe("Running")
  })

  it("does not keep another context's status for a workspace with the same ID", () => {
    const state = new DaemonState()
    state.updateWorkspaces([{ id: "app", context: "a", status: "Running" }])
    state.updateWorkspaces([{ id: "app", context: "b" }])
    expect(state.workspaceList()).toEqual([{ id: "app", context: "b" }])
  })

  it("detects provider changes", () => {
    const state = new DaemonState()
    const providers = [makeProvider("docker")]
    expect(state.updateProviders(providers)).toBe(true)
    expect(state.updateProviders(providers)).toBe(false)
    expect(
      state.updateProviders([
        makeProvider("docker"),
        makeProvider("kubernetes"),
      ]),
    ).toBe(true)
  })

  it("publishes a provider whose only change is its icon revision", () => {
    const state = new DaemonState()
    state.updateProviders([{ name: "harvester", iconRevision: "rev-a" }])

    expect(
      state.updateProviders([{ name: "harvester", iconRevision: "rev-b" }]),
    ).toBe(true)
    expect(state.providerList()[0]).toMatchObject({ iconRevision: "rev-b" })
  })

  it("confirms provider mode changes without mutating other cached data", () => {
    const state = new DaemonState()
    const provider = {
      name: "docker",
      state: { initialized: true, singleMachine: true },
      options: { REGION: "local" },
    }
    const sibling = {
      name: "aws",
      state: { initialized: false, singleMachine: false },
    }
    state.updateProviders([provider, sibling])

    const beforeWrite = state.providerReadRevision()
    expect(state.confirmProviderSingleMachine("docker", false)).toBe(true)
    expect(state.providerReadRevision()).toBe(beforeWrite + 1)
    expect(state.providerList()).toEqual([
      sibling,
      {
        ...provider,
        state: { initialized: true, singleMachine: false },
      },
    ])
    expect(provider.state.singleMachine).toBe(true)
    expect(state.confirmProviderSingleMachine("docker", false)).toBe(false)
    expect(state.confirmProviderSingleMachine("missing", true)).toBe(false)
    expect(state.providerReadRevision()).toBe(beforeWrite + 3)
    expect(state.providerList()).toHaveLength(2)
  })

  it("ignores provider reads started before the last confirmed mode write", () => {
    const state = new DaemonState()
    const original = {
      name: "docker",
      state: { initialized: true, singleMachine: true },
    }
    state.updateProviders([original])
    const readRevision = state.providerReadRevision()

    state.confirmProviderSingleMachine("docker", false)

    expect(
      state.updateProviders(
        [{ name: "docker", state: { initialized: true, singleMachine: true } }],
        readRevision,
      ),
    ).toBe(false)
    expect(state.providerList()[0].state?.singleMachine).toBe(false)
    const freshReadRevision = state.providerReadRevision()
    expect(
      state.updateProviders(
        [
          {
            name: "docker",
            state: { initialized: false, singleMachine: true },
          },
        ],
        freshReadRevision,
      ),
    ).toBe(true)
    expect(state.providerList()[0].state?.singleMachine).toBe(true)
    expect(state.providerList()[0].state?.initialized).toBe(false)
  })

  it("sorts workspaces by lastUsed descending", () => {
    const state = new DaemonState()
    state.updateWorkspaces([
      makeWorkspace("old", "2024-01-01"),
      makeWorkspace("new", "2024-06-01"),
      makeWorkspace("mid", "2024-03-01"),
    ])
    const sorted = state.workspaceList()
    expect(sorted[0].id).toBe("new")
    expect(sorted[1].id).toBe("mid")
    expect(sorted[2].id).toBe("old")
  })

  it("sorts providers by name ascending", () => {
    const state = new DaemonState()
    state.updateProviders([
      makeProvider("zebra"),
      makeProvider("alpha"),
      makeProvider("middle"),
    ])
    const sorted = state.providerList()
    expect(sorted[0].name).toBe("alpha")
    expect(sorted[1].name).toBe("middle")
    expect(sorted[2].name).toBe("zebra")
  })

  it("sorts machines by id ascending", () => {
    const state = new DaemonState()
    state.updateMachines([makeMachine("z-machine"), makeMachine("a-machine")])
    const sorted = state.machineList()
    expect(sorted[0].id).toBe("a-machine")
    expect(sorted[1].id).toBe("z-machine")
  })

  it("detects context changes", () => {
    const state = new DaemonState()
    const contexts: Context[] = [{ name: "default" }, { name: "staging" }]
    expect(state.updateContexts(contexts, "default")).toBe(true)
    expect(state.updateContexts(contexts, "default")).toBe(false)
    expect(state.updateContexts(contexts, "staging")).toBe(true)
  })

  describe("workspaceContext", () => {
    it("returns the workspace's context when known and set", () => {
      const state = new DaemonState()
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {})
      state.updateWorkspaces([
        { id: "ws1", lastUsed: "2024-01-01", context: "team-prod" },
      ])
      expect(state.workspaceContext("ws1")).toBe("team-prod")
      expect(warn).not.toHaveBeenCalled()
      warn.mockRestore()
    })

    it("falls back to active context and warns when workspace exists but context is missing", () => {
      const state = new DaemonState()
      state.updateContexts([{ name: "team-prod" }], "team-prod")
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {})
      state.updateWorkspaces([{ id: "ws1", lastUsed: "2024-01-01" }])
      expect(state.workspaceContext("ws1")).toBe("team-prod")
      expect(warn).toHaveBeenCalledTimes(1)
      expect(warn.mock.calls[0][0]).toContain("ws1")
      expect(warn.mock.calls[0][0]).toContain("no context field")
      warn.mockRestore()
    })

    it("falls back to active context and warns when workspace exists but context is empty string", () => {
      const state = new DaemonState()
      state.updateContexts([{ name: "team-prod" }], "team-prod")
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {})
      state.updateWorkspaces([
        { id: "ws1", lastUsed: "2024-01-01", context: "" },
      ])
      expect(state.workspaceContext("ws1")).toBe("team-prod")
      expect(warn).toHaveBeenCalledTimes(1)
      expect(warn.mock.calls[0][0]).toContain("ws1")
      warn.mockRestore()
    })

    it("falls back to active context and warns when workspace is unknown", () => {
      const state = new DaemonState()
      state.updateContexts([{ name: "team-prod" }], "team-prod")
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {})
      expect(state.workspaceContext("missing")).toBe("team-prod")
      expect(warn).toHaveBeenCalledTimes(1)
      expect(warn.mock.calls[0][0]).toContain("missing")
      expect(warn.mock.calls[0][0]).toContain("not found")
      warn.mockRestore()
    })

    it("falls back to 'default' when the watcher hasn't populated active context yet", () => {
      const state = new DaemonState()
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {})
      expect(state.workspaceContext("missing")).toBe("default")
      expect(warn).toHaveBeenCalledTimes(1)
      warn.mockRestore()
    })
  })
})
