import { get } from "svelte/store"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  mockInvoke,
  mockListen,
  resetTauriMocks,
} from "$lib/__mocks__/tauri.js"
import { toasts } from "./toasts.js"
import {
  destroyWorkspaces,
  initWorkspaces,
  reloadWorkspaces,
  workspaceJobs,
  workspaces,
  workspacesLoading,
} from "./workspaces.js"

vi.mock("./toasts.js", () => ({
  toasts: {
    success: vi.fn(),
    error: vi.fn(() => "toast-1"),
    info: vi.fn(),
    dismiss: vi.fn(),
  },
  notificationHistory: {
    subscribe: () => () => {},
    remove: vi.fn(),
    clear: vi.fn(),
    unreadCount: { subscribe: () => () => {} },
  },
}))

const job = {
  activity: "deleting",
  commandId: "delete",
  state: "running",
  phase: "Closing connections",
}
beforeEach(() => {
  resetTauriMocks()
  vi.clearAllMocks()
  workspaces.set([])
  workspaceJobs.set({})
})
afterEach(() => destroyWorkspaces())
function event(payload: unknown) {
  const call = [...mockListen.mock.calls]
    .reverse()
    .find((call) => call[0] === "workspaces-changed")
  if (!call) throw new Error("workspaces-changed listener was not registered")
  call[1]({ payload })
}
describe("workspace snapshot store", () => {
  it("hydrates jobs and status after a reload without renderer polling", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: job },
    })
    await initWorkspaces()
    expect(get(workspaces)[0].status).toBe("Running")
    expect(get(workspaceJobs).ws).toEqual(job)
    expect(mockInvoke).toHaveBeenCalledWith("workspace_snapshot")
    expect(
      mockInvoke.mock.calls.some((call) => call[0] === "workspace_status"),
    ).toBe(false)
    expect(get(workspacesLoading)).toBe(false)
  })
  it("subscribes before loading and ignores a snapshot older than an event", async () => {
    mockInvoke.mockImplementation(async () => {
      event({
        revision: 3,
        workspaces: [{ id: "ws", status: "Stopped" }],
        jobs: { ws: job },
      })
      return {
        revision: 2,
        workspaces: [{ id: "ws", status: "Running" }],
        jobs: {},
      }
    })
    await initWorkspaces()
    expect(get(workspaces)[0].status).toBe("Stopped")
    expect(get(workspaceJobs).ws).toEqual(job)
    event({ revision: 1, workspaces: [], jobs: {} })
    expect(get(workspaces)).toHaveLength(1)
  })
  it("does not replay a retained terminal success from an early event", async () => {
    mockInvoke.mockImplementation(async () => {
      event({
        revision: 3,
        workspaces: [{ id: "ws", status: "Stopped" }],
        jobs: { ws: { ...job, state: "succeeded", commandId: "old-stop" } },
      })
      return {
        revision: 2,
        workspaces: [{ id: "ws", status: "Running" }],
        jobs: {},
      }
    })

    await initWorkspaces()

    expect(get(workspaces)[0].status).toBe("Stopped")
    expect(get(workspaceJobs).ws.state).toBe("succeeded")
    expect(toasts.success).not.toHaveBeenCalled()
    expect(toasts.error).not.toHaveBeenCalled()
  })
  it("does not replay a retained terminal failure from an early event", async () => {
    mockInvoke.mockImplementation(async () => {
      event({
        revision: 3,
        workspaces: [{ id: "ws", status: "Running" }],
        jobs: {
          ws: {
            ...job,
            activity: "stopping",
            commandId: "old-stop",
            state: "failed",
            error: "provider unavailable",
          },
        },
      })
      return {
        revision: 2,
        workspaces: [{ id: "ws", status: "Running" }],
        jobs: {},
      }
    })

    await initWorkspaces()

    expect(get(workspaceJobs).ws.error).toBe("provider unavailable")
    expect(toasts.success).not.toHaveBeenCalled()
    expect(toasts.error).not.toHaveBeenCalled()
  })
  it("disposes listeners that resolve after destruction", async () => {
    let resolve!: (unlisten: () => void) => void
    const stop = vi.fn()
    mockListen.mockImplementation(
      () =>
        new Promise((done) => {
          resolve = done
        }),
    )
    const init = initWorkspaces()
    destroyWorkspaces()
    resolve(stop)
    await init
    expect(stop).toHaveBeenCalledOnce()
    expect(mockInvoke).not.toHaveBeenCalled()
  })
  it("ignores an old initialization after a new one", async () => {
    let release!: (value: unknown) => void
    mockInvoke.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = resolve
        }),
    )
    const first = initWorkspaces()
    await Promise.resolve()
    await Promise.resolve()
    mockInvoke.mockResolvedValue({
      revision: 4,
      workspaces: [{ id: "new" }],
      jobs: {},
    })
    await initWorkspaces()
    release({ revision: 100, workspaces: [{ id: "old" }], jobs: {} })
    await first
    expect(get(workspaces)[0].id).toBe("new")
  })
  it("stays silent while a job runs or reconciles, then confirms once", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: job },
    })
    await initWorkspaces()
    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: { ...job, state: "reconciling", phase: "Refreshing list" } },
    })
    expect(toasts.success).not.toHaveBeenCalled()
    expect(toasts.error).not.toHaveBeenCalled()
    event({
      revision: 3,
      workspaces: [],
      jobs: { ws: { ...job, state: "succeeded" } },
    })
    expect(toasts.success).toHaveBeenCalledTimes(1)
    expect(toasts.success).toHaveBeenCalledWith("ws: Workspace deleted")
  })
  it("reports an operation failure once, sticky, with the operation named", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: { ...job, activity: "stopping", commandId: "stop" } },
    })
    await initWorkspaces()
    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: {
        ws: {
          ...job,
          activity: "stopping",
          commandId: "stop",
          state: "failed",
          error: "provider unavailable",
        },
      },
    })
    expect(toasts.error).toHaveBeenCalledTimes(1)
    expect(toasts.error).toHaveBeenCalledWith(
      "ws: Stop failed - provider unavailable",
      {
        sticky: true,
        action: { label: "View logs", onClick: expect.any(Function) },
      },
    )
  })
  it("dismisses a failure message once its workspace is deleted", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Stopped" }],
      jobs: {},
    })
    await initWorkspaces()
    const failed = {
      ...job,
      activity: "starting",
      commandId: "start",
      state: "failed",
      error: "boom",
    }
    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Stopped" }],
      jobs: { ws: failed },
    })
    expect(toasts.dismiss).not.toHaveBeenCalled()
    event({ revision: 3, workspaces: [], jobs: {} })
    expect(toasts.dismiss).toHaveBeenCalledExactlyOnceWith("toast-1")
  })
  it("toasts when a terminal job is the first observation of its command", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: {},
    })
    await initWorkspaces()
    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Stopped" }],
      jobs: {
        ws: {
          ...job,
          activity: "stopping",
          commandId: "stop",
          state: "succeeded",
        },
      },
    })
    expect(toasts.success).toHaveBeenCalledTimes(1)
    expect(toasts.success).toHaveBeenCalledWith("ws: Workspace stopped")
  })
  it("resets seed semantics after destroy and re-initialization", async () => {
    mockInvoke.mockResolvedValueOnce({
      revision: 1,
      workspaces: [{ id: "ws", status: "Stopped" }],
      jobs: {
        ws: {
          ...job,
          state: "succeeded",
          commandId: "old-stop",
        },
      },
    })
    await initWorkspaces()
    expect(toasts.success).not.toHaveBeenCalled()

    destroyWorkspaces()
    mockInvoke.mockResolvedValueOnce({
      revision: 1,
      workspaces: [{ id: "ws", status: "Stopped" }],
      jobs: {
        ws: {
          ...job,
          state: "succeeded",
          commandId: "retained-stop",
        },
      },
    })
    await initWorkspaces()
    expect(toasts.success).not.toHaveBeenCalled()

    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: {
        ws: {
          ...job,
          state: "succeeded",
          commandId: "new-start",
          activity: "starting",
        },
      },
    })
    expect(toasts.success).toHaveBeenCalledTimes(1)
    expect(toasts.success).toHaveBeenCalledWith("ws: Workspace running")
  })
  it("waits for terminal state before toasting a reconciling failure", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: { ...job, activity: "stopping", commandId: "stop" } },
    })
    await initWorkspaces()

    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: {
        ws: {
          ...job,
          activity: "stopping",
          commandId: "stop",
          state: "reconciling",
          error: "provider unavailable",
        },
      },
    })
    expect(toasts.error).not.toHaveBeenCalled()

    event({
      revision: 3,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: {
        ws: {
          ...job,
          activity: "stopping",
          commandId: "stop",
          state: "failed",
          error: "provider unavailable",
        },
      },
    })
    expect(toasts.error).toHaveBeenCalledTimes(1)
  })
  it("does not toast while a refresh is stalled", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: job },
    })
    await initWorkspaces()
    event({
      revision: 2,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: { ...job, state: "reconciling", refreshError: "offline" } },
    })
    expect(toasts.success).not.toHaveBeenCalled()
    expect(toasts.error).not.toHaveBeenCalled()
  })
  it("does not toast ready while log persistence remains unconfirmed", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: job },
    })
    await initWorkspaces()
    for (const revision of [2, 3])
      event({
        revision,
        workspaces: [{ id: "ws", status: "Running" }],
        jobs: {
          ws: {
            ...job,
            state: "reconciling",
            logError: "Workspace log could not be saved: disk unavailable",
          },
        },
      })
    expect(toasts.success).not.toHaveBeenCalled()
    expect(toasts.error).not.toHaveBeenCalled()
  })
  it("retains a deleted workspace row while its log warning is unresolved", async () => {
    mockInvoke.mockResolvedValue({
      revision: 1,
      workspaces: [{ id: "ws", status: "Running" }],
      jobs: { ws: job },
    })
    await initWorkspaces()
    event({
      revision: 2,
      workspaces: [],
      jobs: {
        ws: {
          ...job,
          activity: "deleting",
          state: "reconciling",
          logError: "Workspace log could not be saved: disk unavailable",
        },
      },
    })
    expect(get(workspaces).map((workspace) => workspace.id)).toEqual(["ws"])
    expect(toasts.success).not.toHaveBeenCalled()
  })
  it("leaves existing observations intact when snapshot loading fails", async () => {
    workspaces.set([{ id: "ws", status: "Running" }])
    mockInvoke.mockRejectedValue(new Error("offline"))
    await initWorkspaces()
    expect(get(workspaces)[0].status).toBe("Running")
    expect(get(workspacesLoading)).toBe(false)
  })
})

describe("reloadWorkspaces", () => {
  beforeEach(async () => {
    await initWorkspaces()
  })

  it("replaces the store from the main-process snapshot", async () => {
    mockInvoke.mockResolvedValue({
      revision: 5,
      workspaces: [{ id: "ws", uid: "u1", displayName: "Label" }],
      jobs: {},
    })
    await reloadWorkspaces()
    expect(mockInvoke).toHaveBeenCalledWith("workspace_snapshot")
    expect(get(workspaces)[0].displayName).toBe("Label")
  })

  it("does not let an older snapshot overwrite a newer one", async () => {
    mockInvoke.mockResolvedValueOnce({
      revision: 7,
      workspaces: [{ id: "ws", displayName: "Newer" }],
      jobs: {},
    })
    await reloadWorkspaces()
    mockInvoke.mockResolvedValueOnce({
      revision: 6,
      workspaces: [{ id: "ws", displayName: "Older" }],
      jobs: {},
    })
    await reloadWorkspaces()
    expect(get(workspaces)[0].displayName).toBe("Newer")
  })

  it("keeps the current list when the snapshot cannot be loaded", async () => {
    workspaces.set([{ id: "ws", displayName: "Kept" }])
    mockInvoke.mockRejectedValue(new Error("offline"))
    await expect(reloadWorkspaces()).resolves.toBeUndefined()
    expect(get(workspaces)[0].displayName).toBe("Kept")
  })
})
