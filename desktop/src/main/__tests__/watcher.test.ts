import { EventEmitter } from "node:events"
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, join } from "node:path"
import { PassThrough } from "node:stream"
import { fileURLToPath } from "node:url"
import { afterEach, describe, expect, it, vi } from "vitest"
import {
  DaemonState,
  type Workspace,
  type WorkspaceRef,
  workspaceKey,
} from "../state.js"
import {
  isIgnoredWatchPath,
  parseProviderEntries,
  Watcher,
} from "../watcher.js"
import { WorkspaceJobs } from "../workspace-jobs.js"

const fixtureDir = join(
  dirname(fileURLToPath(import.meta.url)),
  "../../../test-fixtures/provider-icons",
)

function makeWatcher(
  runProviderList: () => Promise<Record<string, unknown>>,
  workspaces: Workspace[] = [],
  runRaw: (args: string[]) => Promise<unknown> = async () => ({}),
  getMainWindow: () => unknown = () => null,
) {
  const state = {
    updateProviders: vi.fn().mockReturnValue(false),
    updateWorkspaces: vi.fn().mockReturnValue(false),
    providerReadRevision: vi.fn().mockReturnValue(0),
    providerList: vi.fn().mockReturnValue([]),
    workspaceList: vi.fn().mockReturnValue(workspaces),
    currentContext: vi.fn(() => "default"),
    updateWorkspaceStatus: vi.fn(
      (ref: WorkspaceRef, status?: string, statusError?: string) => {
        const workspace = workspaces.find(
          (item) => workspaceKey(item) === workspaceKey(ref),
        )
        if (!workspace) return false
        const next = status ?? workspace.status
        if (workspace.status === next && workspace.statusError === statusError)
          return false
        workspace.status = next
        workspace.statusError = statusError
        return true
      },
    ),
  }
  const cli = {
    run: vi.fn((args: string[]) => {
      if (args[0] === "provider" && args[1] === "list") {
        return runProviderList()
      }
      return Promise.resolve([])
    }),
    runRaw: vi.fn(runRaw),
    stream: vi.fn(() => Object.assign(new EventEmitter(), { kill: vi.fn() })),
  }
  const providerJobs = { snapshot: vi.fn().mockReturnValue({}) }
  const workspaceJobs = new WorkspaceJobs()
  const watcher = new Watcher({
    cli: cli as never,
    state: state as never,
    getMainWindow: getMainWindow as never,
    providerJobs: providerJobs as never,
    workspaceJobs: workspaceJobs as never,
  })
  return { watcher, cli, state, workspaceJobs }
}

describe("isIgnoredWatchPath", () => {
  it("skips sockets and log directories but not state files", () => {
    const socket = { isSocket: () => true }
    const file = { isSocket: () => false }

    expect(isIgnoredWatchPath("/home/u/.devsy/devsy-local.sock")).toBe(true)
    expect(isIgnoredWatchPath("/home/u/.devsy/agent", socket)).toBe(true)
    expect(isIgnoredWatchPath("/home/u/.devsy/logs/a.log", file)).toBe(true)
    expect(isIgnoredWatchPath("/home/u/.devsy/config.yaml", file)).toBe(false)
  })
})

describe("parseProviderEntries", () => {
  it("maps the authoritative deprecation flag and defaults it for older CLI output", () => {
    const [deprecated, legacy, external] = parseProviderEntries({
      deprecated: {
        config: { name: "custom-builtin-name" },
        deprecated: true,
      },
      legacy: { config: { name: "legacy-provider" } },
      external: {
        config: {
          name: "microsandbox",
          source: { github: "example/provider" },
        },
        deprecated: false,
      },
    })

    expect(deprecated).toMatchObject({
      name: "custom-builtin-name",
      deprecated: true,
    })
    expect(legacy).toMatchObject({ name: "legacy-provider", deprecated: false })
    expect(external).toMatchObject({ name: "microsandbox", deprecated: false })
  })

  it("carries provider-owned icon fields from the CLI list JSON to renderer fields", () => {
    const raw = JSON.parse(
      readFileSync(join(fixtureDir, "provider-list.json"), "utf8"),
    )

    const [provider] = parseProviderEntries(raw)

    expect(provider).toMatchObject({
      name: "my-docker-fleet",
      icon: "assets/light.svg",
      iconDark: "assets/dark.svg",
      iconRevision: "rev-a",
    })
  })

  it("defaults icon fields to empty strings for providers without icons", () => {
    const [provider] = parseProviderEntries({
      plain: { config: { name: "plain" } },
    })

    expect(provider).toMatchObject({
      icon: "",
      iconDark: "",
      iconRevision: "",
    })
  })
})

describe("Watcher.refreshProviders", () => {
  it("does not run concurrently with another in-flight provider query", async () => {
    let inFlight = 0
    let concurrentCalls = 0
    const { watcher } = makeWatcher(async () => {
      inFlight++
      if (inFlight > 1) concurrentCalls++
      await new Promise((r) => setTimeout(r, 20))
      inFlight--
      return {}
    })

    const first = watcher.refreshProviders()
    const second = watcher.refreshProviders()
    await Promise.all([first, second])

    expect(concurrentCalls).toBe(0)
  })

  it("does not start the second query until the first has finished", async () => {
    const events: string[] = []
    let releaseFirst!: () => void
    const { watcher } = makeWatcher(async () => {
      const id = events.filter((e) => e.startsWith("start")).length + 1
      events.push(`start-${id}`)
      if (id === 1) {
        await new Promise<void>((resolve) => {
          releaseFirst = resolve
        })
      }
      events.push(`end-${id}`)
      return {}
    })

    const first = watcher.refreshProviders()
    await Promise.resolve() // let the first query actually start
    const second = watcher.refreshProviders()
    await Promise.resolve()
    releaseFirst()
    await Promise.all([first, second])

    expect(events).toEqual(["start-1", "end-1", "start-2", "end-2"])
  })

  it("discards a provider snapshot read before a confirmed mode write", async () => {
    let release!: (value: Record<string, unknown>) => void
    const state = new DaemonState()
    state.updateProviders([
      { name: "docker", state: { initialized: true, singleMachine: true } },
    ])
    const cli = {
      run: vi.fn(
        () =>
          new Promise<Record<string, unknown>>((resolve) => {
            release = resolve
          }),
      ),
    }
    const watcher = new Watcher({
      cli: cli as never,
      state,
      getMainWindow: () => null,
      providerJobs: { snapshot: () => ({}) } as never,
      workspaceJobs: new WorkspaceJobs(),
    })

    const polling = watcher.refreshProviders()
    await vi.waitFor(() => expect(cli.run).toHaveBeenCalledOnce())
    state.confirmProviderSingleMachine("docker", false)
    release({
      docker: {
        config: { name: "docker" },
        state: { initialized: true, singleMachine: true },
      },
    })
    await polling

    expect(state.providerList()[0].state?.singleMachine).toBe(false)
  })

  it("reads providers from the CLI after a mode write instead of the daemon cache", async () => {
    const state = new DaemonState()
    state.updateProviders([
      { name: "docker", state: { initialized: true, singleMachine: false } },
    ])
    state.confirmProviderSingleMachine("docker", false)
    const daemon = {
      listProviders: vi.fn(async () => ({
        docker: {
          config: { name: "docker" },
          state: { initialized: true, singleMachine: false },
        },
      })),
    }
    const cli = {
      run: vi.fn(async () => ({
        docker: {
          config: { name: "docker" },
          state: { initialized: true, singleMachine: true },
        },
      })),
    }
    const watcher = new Watcher({
      cli: cli as never,
      daemon: daemon as never,
      state,
      getMainWindow: () => null,
      providerJobs: { snapshot: () => ({}) } as never,
      workspaceJobs: new WorkspaceJobs(),
    })

    await watcher.refreshProviders()

    expect(daemon.listProviders).not.toHaveBeenCalled()
    expect(cli.run).toHaveBeenCalledExactlyOnceWith(["provider", "list"])
    expect(state.providerList()[0].state?.singleMachine).toBe(true)
  })
})

describe("Watcher.refreshWorkspaceStatuses", () => {
  it("limits status queries to six concurrent workers", async () => {
    const workspaces = Array.from({ length: 12 }, (_, i) => ({
      id: `ws-${i}`,
    }))
    let inFlight = 0
    let maxInFlight = 0
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => {
        inFlight++
        maxInFlight = Math.max(maxInFlight, inFlight)
        await new Promise((resolve) => setTimeout(resolve, 5))
        inFlight--
        return JSON.stringify({ state: "running" })
      },
    )

    await watcher.refreshWorkspaceStatuses()

    expect(maxInFlight).toBe(6)
  })

  it("serializes explicit refreshes and preserves status on failure", async () => {
    const workspaces = [{ id: "ws-1", status: "running" }]
    let inFlight = 0
    let maxInFlight = 0
    let calls = 0
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => {
        calls++
        inFlight++
        maxInFlight = Math.max(maxInFlight, inFlight)
        await new Promise((resolve) => setTimeout(resolve, 5))
        inFlight--
        if (calls === 1) throw new Error("offline")
        return JSON.stringify({ state: "stopped" })
      },
    )

    await Promise.all([
      watcher.refreshWorkspaceStatuses(),
      watcher.refreshWorkspaceStatus("ws-1"),
    ])

    expect(maxInFlight).toBe(1)
    expect(workspaces[0].status).toBe("stopped")
  })

  it("batches one broadcast for multiple changed statuses", async () => {
    const workspaces = [
      { id: "ws-1", status: "running" },
      { id: "ws-2", status: "busy" },
    ]
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => JSON.stringify({ state: "stopped" }),
    )
    const broadcast = vi.spyOn(watcher, "broadcastWorkspaces")

    await watcher.refreshWorkspaceStatuses()

    expect(broadcast).toHaveBeenCalledTimes(1)
  })

  it("publishes statuses while slower ones are still being read", async () => {
    const workspaces = [
      { id: "quick", status: "busy" },
      { id: "slow", status: "busy" },
    ]
    let release = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    let calls = 0
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => {
        if (++calls === 2) await held
        return JSON.stringify({ state: "stopped" })
      },
    )
    const broadcast = vi.spyOn(watcher, "broadcastWorkspaces")

    const polling = watcher.refreshWorkspaceStatuses()
    await vi.waitFor(() => expect(broadcast).toHaveBeenCalledTimes(1))
    release()
    await polling

    expect(broadcast).toHaveBeenCalledTimes(2)
  })

  it("continues polling after a failed query", async () => {
    const workspaces = [{ id: "ws-1", status: "running" }]
    let calls = 0
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => {
        calls++
        if (calls === 1) throw new Error("offline")
        return JSON.stringify({ state: "stopped" })
      },
    )

    await watcher.refreshWorkspaceStatuses()
    expect(workspaces[0].status).toBe("running")
    await watcher.refreshWorkspaceStatuses()
    expect(workspaces[0].status).toBe("stopped")
  })

  it("supports targeted refreshes", async () => {
    const workspaces = [
      { id: "ws-1", status: "running" },
      { id: "ws-2", status: "running" },
    ]
    const queried: string[] = []
    const { watcher } = makeWatcher(
      async () => ({}),
      workspaces,
      async (args) => {
        queried.push(args[2])
        return JSON.stringify({ state: "stopped" })
      },
    )

    await watcher.refreshWorkspaceStatus("ws-2")

    expect(queried).toEqual(["ws-2"])
    expect(workspaces[0].status).toBe("running")
    expect(workspaces[1].status).toBe("stopped")
  })
})

describe("workspace status ordering", () => {
  it("discards an observation started before an operation", async () => {
    let release!: (value: string) => void
    const { watcher, state, workspaceJobs } = makeWatcher(
      async () => ({}),
      [{ id: "ws", status: "Running" }],
      () =>
        new Promise<string>((resolve) => {
          release = resolve
        }),
    )
    const polling = watcher.refreshWorkspaceStatuses()
    await Promise.resolve()
    workspaceJobs.start("ws", "stopping", "stop")
    release('{"state":"Running"}')
    await polling
    expect(state.updateWorkspaceStatus).not.toHaveBeenCalled()
  })
  it("propagates targeted refresh failure without poisoning subsequent refreshes", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws" }],
      async () => {
        throw new Error("offline")
      },
    )
    await expect(watcher.refreshWorkspaceStatus("ws")).rejects.toThrow(
      "offline",
    )
    cli.runRaw.mockResolvedValue('{"state":"Stopped"}')
    await expect(watcher.refreshWorkspaceStatus("ws")).resolves.toBeUndefined()
  })
})

describe("Watcher job broadcasts", () => {
  it.each(
    ["success", "failure"].flatMap((outcome) =>
      ["send", "lookup", "window", "contents"].map((boundary) => [
        outcome,
        boundary,
      ]),
    ),
  )(
    "keeps %s reconciliation independent of renderer %s failure",
    async (outcome, boundary) => {
      const state = new DaemonState()
      const workspaceJobs = new WorkspaceJobs()
      const send = vi.fn()
      const win = {
        isDestroyed: vi.fn(() => false),
        webContents: { isDestroyed: vi.fn(() => false), send },
      }
      const getMainWindow = vi.fn(() => win)
      const cli = {
        run: vi.fn(async () => [{ id: "ws", context: "default" }]),
        runRaw: vi.fn(async () => JSON.stringify({ state: "running" })),
      }
      const watcher = new Watcher({
        cli: cli as never,
        state,
        getMainWindow: getMainWindow as never,
        providerJobs: { snapshot: () => ({}) } as never,
        workspaceJobs,
      })
      workspaceJobs.onChange(() => watcher.broadcastWorkspaces())
      const refresh = vi.fn(async () => {
        await watcher.refreshWorkspaces()
        await watcher.refreshWorkspaceStatus("ws")
        watcher.broadcastWorkspaces()
      })
      workspaceJobs.setRefresh(refresh)
      const generation = workspaceJobs.start("ws", "creating", "first")
      send.mockClear()
      if (boundary === "send")
        send.mockImplementation(() => {
          throw new Error("renderer delivery failed")
        })
      if (boundary === "lookup")
        getMainWindow.mockImplementation(() => {
          throw new Error("window lookup failed")
        })
      if (boundary === "window") win.isDestroyed.mockReturnValue(true)
      if (boundary === "contents")
        win.webContents.isDestroyed.mockReturnValue(true)
      expect(() =>
        workspaceJobs.phase("ws", "first", "Launching command"),
      ).not.toThrow()
      expect(() =>
        workspaceJobs.progress("ws", "first", {
          phase: "building_image",
          state: "started",
        }),
      ).not.toThrow()
      const originalError = outcome === "failure" ? "invalid ID" : undefined
      await expect(
        workspaceJobs.finish("ws", generation, originalError),
      ).resolves.toBeUndefined()
      expect(refresh).toHaveBeenCalledOnce()
      expect(cli.run).toHaveBeenCalledExactlyOnceWith([
        "workspace",
        "list",
        "--skip-platform",
      ])
      expect(cli.runRaw).toHaveBeenCalledOnce()
      expect(workspaceJobs.get("ws")).toMatchObject({
        state: outcome === "failure" ? "failed" : "succeeded",
        error: originalError,
        refreshError: undefined,
      })
      if (boundary === "window" || boundary === "contents")
        expect(send).not.toHaveBeenCalled()
      expect(() => workspaceJobs.start("ws", "creating", "retry")).not.toThrow()
      expect(workspaceJobs.get("ws")).toMatchObject({
        commandId: "retry",
        state: "running",
      })
    },
  )
})

describe("Watcher log confirmation", () => {
  it.each([undefined, "command denied"])(
    "preserves log failures through polling and manual refresh (%s)",
    async (error) => {
      const { watcher, workspaceJobs } = makeWatcher(async () => ({}))
      const refresh = vi
        .fn()
        .mockRejectedValueOnce(new Error("offline"))
        .mockResolvedValue(undefined)
      workspaceJobs.setRefresh(refresh)
      const generation = workspaceJobs.start("ws", "creating", "first")
      await workspaceJobs.finish(
        "ws",
        generation,
        error,
        "Workspace log could not be saved: disk unavailable",
      )
      await (watcher as unknown as { pollOnce(): Promise<void> }).pollOnce()
      expect(refresh).not.toHaveBeenCalled()
      await workspaceJobs.retryRefresh("ws")
      expect(workspaceJobs.get("ws")?.refreshError).toBe("offline")
      await (watcher as unknown as { pollOnce(): Promise<void> }).pollOnce()
      for (let i = 0; i < 20; i++) await Promise.resolve()
      if (error) await workspaceJobs.retryRefresh("ws")
      expect(refresh).toHaveBeenCalledTimes(2)
      await workspaceJobs.retryRefresh("ws")
      expect(workspaceJobs.get("ws")).toMatchObject({
        state: error ? "failed" : "reconciling",
        logError: "Workspace log could not be saved: disk unavailable",
        refreshError: undefined,
        error,
      })
      const next = workspaceJobs.start("ws", "creating", "retry")
      expect(next).not.toBe(generation)
      expect(workspaceJobs.get("ws")?.state).toBe("running")
      expect(workspaceJobs.get("ws")?.logError).toBeUndefined()
      await workspaceJobs.finish("ws", generation)
      expect(workspaceJobs.get("ws")?.commandId).toBe("retry")
    },
  )
})

describe("Watcher workspace list freshness", () => {
  function makeListWatcher(daemonList: ReturnType<typeof vi.fn>) {
    const state = new DaemonState()
    const cli = { run: vi.fn(async () => []) }
    const watcher = new Watcher({
      cli: cli as never,
      daemon: { listWorkspaces: daemonList } as never,
      state,
      getMainWindow: () => null,
      providerJobs: { snapshot: () => ({}) } as never,
      workspaceJobs: new WorkspaceJobs(),
    })
    return { watcher, state, cli }
  }

  it("asks the daemon to bypass its list cache on an explicit refresh", async () => {
    const daemonList = vi.fn(async () => [{ id: "ws", displayName: "New" }])
    const { watcher, state } = makeListWatcher(daemonList)

    await watcher.refreshWorkspaces()

    expect(daemonList).toHaveBeenCalledExactlyOnceWith({ fresh: true })
    expect(state.workspaceList()[0].displayName).toBe("New")
  })

  it("uses the daemon cache for scheduled polls", async () => {
    const daemonList = vi.fn(async () => [{ id: "ws" }])
    const { watcher } = makeListWatcher(daemonList)

    await (
      watcher as unknown as { pollWorkspaces(strict?: boolean): Promise<void> }
    ).pollWorkspaces()

    expect(daemonList).toHaveBeenCalledExactlyOnceWith({ fresh: false })
  })
})

describe("Watcher workspace status source", () => {
  function makeStatusWatcher(workspaceStatus: ReturnType<typeof vi.fn>) {
    const state = new DaemonState()
    state.updateWorkspaces([{ id: "ws" }] as never)
    const cli = {
      runRaw: vi.fn(async () => JSON.stringify({ state: "Stopped" })),
    }
    const watcher = new Watcher({
      cli: cli as never,
      daemon: { workspaceStatus } as never,
      state,
      getMainWindow: () => null,
      providerJobs: { snapshot: () => ({}) } as never,
      workspaceJobs: new WorkspaceJobs(),
    })
    return { watcher, state, cli }
  }

  it("asks the daemon without starting a CLI process", async () => {
    const workspaceStatus = vi.fn(async () =>
      JSON.stringify({ state: "Running" }),
    )
    const { watcher, state, cli } = makeStatusWatcher(workspaceStatus)

    await watcher.refreshWorkspaceStatus("ws")

    expect(workspaceStatus).toHaveBeenCalledExactlyOnceWith("ws")
    expect(cli.runRaw).not.toHaveBeenCalled()
    expect(state.workspaceList()[0].status).toBe("Running")
  })

  it("falls back to the CLI when the daemon cannot answer", async () => {
    const { watcher, state, cli } = makeStatusWatcher(
      vi.fn(async () => {
        throw new Error("daemon /status: 404")
      }),
    )

    await watcher.refreshWorkspaceStatus("ws")

    expect(cli.runRaw).toHaveBeenCalledOnce()
    expect(state.workspaceList()[0].status).toBe("Stopped")
  })
})

describe("Watcher scheduled status polling", () => {
  const visibleWindow = {
    isDestroyed: () => false,
    isVisible: () => true,
    isMinimized: () => false,
  }
  const trayWindow = { ...visibleWindow, isVisible: () => false }
  const scheduled = (watcher: Watcher) =>
    (
      watcher as unknown as { scheduleWorkspaceStatusPoll: () => void }
    ).scheduleWorkspaceStatusPoll()
  const settle = () => new Promise((resolve) => setTimeout(resolve, 10))

  it("skips scheduled status polls while the window is hidden", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws-1" }],
      async () => JSON.stringify({ state: "running" }),
      () => trayWindow,
    )

    scheduled(watcher)
    await settle()

    expect(cli.runRaw).not.toHaveBeenCalled()
  })

  it("backs off a failing workspace on scheduled polls only", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws-1" }],
      async () => {
        throw new Error("offline")
      },
      () => visibleWindow,
    )

    scheduled(watcher)
    await settle()
    scheduled(watcher)
    await settle()
    expect(cli.runRaw).toHaveBeenCalledTimes(1)

    await watcher.refreshWorkspaceStatuses()
    expect(cli.runRaw).toHaveBeenCalledTimes(2)
  })

  it("resumes scheduled polls after the backoff expires", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws-1" }],
      async () => {
        throw new Error("offline")
      },
      () => visibleWindow,
    )

    scheduled(watcher)
    await settle()
    expect(cli.runRaw).toHaveBeenCalledTimes(1)

    const now = Date.now()
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(now + 6 * 60_000)
    scheduled(watcher)
    await settle()
    nowSpy.mockRestore()

    expect(cli.runRaw).toHaveBeenCalledTimes(2)
  })

  it("drops backoff for workspaces that leave the list", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws-1" }],
      async () => {
        throw new Error("offline")
      },
      () => visibleWindow,
    )

    scheduled(watcher)
    await settle()
    await watcher.refreshWorkspaces()
    scheduled(watcher)
    await settle()

    expect(cli.runRaw).toHaveBeenCalledTimes(2)
  })

  it("does not rerun immediately when a tick overlaps a running sweep", async () => {
    let release: () => void = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "ws-1" }],
      async () => {
        await gate
        return JSON.stringify({ state: "running" })
      },
      () => visibleWindow,
    )

    scheduled(watcher)
    scheduled(watcher)
    release()
    await settle()

    expect(cli.runRaw).toHaveBeenCalledTimes(1)
  })
})

describe("load errors", () => {
  it("reports a failed provider poll and clears it on recovery", async () => {
    let fail = true
    const send = vi.fn()
    const window = {
      isDestroyed: () => false,
      webContents: { send, isDestroyed: () => false },
    }
    const { watcher } = makeWatcher(
      async () => {
        if (fail) throw new Error("cli is broken")
        return {}
      },
      [],
      undefined,
      () => window,
    )
    const last = () =>
      send.mock.calls
        .filter(([channel]) => channel === "providers-changed")
        .at(-1)?.[1]

    await watcher.refreshProviders()
    expect(last()).toMatchObject({ loadError: "cli is broken" })

    fail = false
    await watcher.refreshProviders()
    expect(last()?.loadError).toBeUndefined()
  })

  it("puts a failed workspace poll in the snapshot until it recovers", async () => {
    const { watcher, cli } = makeWatcher(async () => ({}))
    cli.run.mockRejectedValueOnce(new Error("cli is broken"))

    await expect(watcher.refreshWorkspaces()).rejects.toThrow("cli is broken")
    expect(watcher.workspaceSnapshot().loadError).toBe("cli is broken")

    await watcher.refreshWorkspaces()
    expect(watcher.workspaceSnapshot().loadError).toBeUndefined()
  })
})

describe("scheduled provider polls", () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllEnvs()
  })

  it("lists providers far less often than it polls, while files are watched", async () => {
    const home = mkdtempSync(join(tmpdir(), "devsy-watcher-"))
    mkdirSync(join(home, ".devsy"))
    vi.stubEnv("HOME", home)
    vi.stubEnv("USERPROFILE", home)
    vi.useFakeTimers()
    const window = {
      isDestroyed: () => false,
      isVisible: () => true,
      isMinimized: () => false,
      webContents: { send: vi.fn(), isDestroyed: () => false },
    }
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [],
      undefined,
      () => window,
    )
    const calls = (command: string) =>
      cli.run.mock.calls.filter(([args]) => args[0] === command).length

    await watcher.start()
    await vi.advanceTimersByTimeAsync(27_000)
    expect(calls("workspace")).toBe(10)
    expect(calls("provider")).toBe(1)

    await vi.advanceTimersByTimeAsync(3000)
    expect(calls("provider")).toBe(2)

    watcher.stop()
    rmSync(home, { recursive: true, force: true })
  })
})

describe("workspace status stream", () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it("marks the last known running state stale when a status poll fails", async () => {
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      [{ id: "app", context: "default", status: "Running" }],
      async () => '{"state":"Running"}',
    )
    cli.runRaw.mockRejectedValueOnce(new Error("runtime offline"))
    await watcher.refreshWorkspaceStatuses()
    expect(watcher.workspaceSnapshot().workspaces[0]).toMatchObject({
      status: "Running",
      statusError: "runtime offline",
    })
    await watcher.refreshWorkspaceStatuses()
    expect(
      watcher.workspaceSnapshot().workspaces[0].statusError,
    ).toBeUndefined()
  })

  it("ignores streamed status for the same ID in another context", async () => {
    vi.useFakeTimers()
    const stdout = new PassThrough()
    const workspaces = [{ id: "app", context: "b", status: "Stopped" }]
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => '{"state":"Stopped","context":"b"}',
      () => ({
        isDestroyed: () => false,
        isVisible: () => true,
        isMinimized: () => false,
      }),
    )
    cli.stream.mockReturnValue(
      Object.assign(new EventEmitter(), { stdout, kill: vi.fn() }),
    )
    try {
      await watcher.start()
      cli.runRaw.mockClear()
      stdout.write(
        '{"kind":"workspace","schemaVersion":1,"workspace":{"id":"app","context":"a","state":"Running"}}\n{"kind":"synced","schemaVersion":1}\n',
      )
      await vi.advanceTimersByTimeAsync(0)
      expect(workspaces[0].status).toBe("Stopped")
      await vi.advanceTimersByTimeAsync(10_000)
      expect(cli.runRaw).toHaveBeenCalledWith(
        expect.arrayContaining(["--context", "b"]),
      )
    } finally {
      watcher.stop()
    }
  })

  it("reports the last known status and falls back when the stream reports an error", async () => {
    vi.useFakeTimers()
    const stdout = new PassThrough()
    const workspaces = [{ id: "app", context: "default" }]
    const send = vi.fn()
    const { watcher, cli } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => {
        throw new Error("runtime offline")
      },
      () => ({
        isDestroyed: () => false,
        isVisible: () => true,
        isMinimized: () => false,
        webContents: { send, isDestroyed: () => false },
      }),
    )
    cli.stream.mockReturnValue(
      Object.assign(new EventEmitter(), { stdout, kill: vi.fn() }),
    )
    try {
      await watcher.start()
      stdout.write(
        '{"kind":"workspace","schemaVersion":1,"workspace":{"id":"app","context":"default","state":"Running","statusError":"runtime offline"}}\n{"kind":"synced","schemaVersion":1}\n',
      )
      await vi.advanceTimersByTimeAsync(0)
      expect(send).toHaveBeenCalledWith(
        "workspaces-changed",
        expect.objectContaining({
          workspaces: [
            expect.objectContaining({
              id: "app",
              status: "Running",
              statusError: "runtime offline",
            }),
          ],
        }),
      )
      cli.runRaw.mockClear()
      cli.runRaw.mockResolvedValue('{"state":"Stopped"}')
      await vi.advanceTimersByTimeAsync(30_000)
      expect(cli.runRaw).toHaveBeenCalled()
      expect(workspaces[0]).toMatchObject({ status: "Stopped" })
      expect(
        watcher.workspaceSnapshot().workspaces[0].statusError,
      ).toBeUndefined()
    } finally {
      watcher.stop()
    }
  })

  it("applies streamed states and stops polling the workspaces it covers", async () => {
    vi.useFakeTimers()
    const stdout = new PassThrough()
    const child = Object.assign(new EventEmitter(), {
      stdout,
      stderr: new PassThrough(),
      stdin: new PassThrough(),
      kill: vi.fn(),
    })
    const workspaces = [{ id: "a", status: "Stopped" }]
    const window = {
      isDestroyed: () => false,
      isVisible: () => true,
      isMinimized: () => false,
      webContents: { send: vi.fn(), isDestroyed: () => false },
    }
    const { watcher, cli, state } = makeWatcher(
      async () => ({}),
      workspaces,
      async () => '{"state":"Stopped"}',
      () => window,
    )
    Object.assign(cli, { stream: vi.fn(() => child) })
    Object.assign(state, {
      updateMachines: vi.fn().mockReturnValue(false),
      updateContexts: vi.fn().mockReturnValue(false),
      currentContext: vi.fn().mockReturnValue("default"),
    })
    await watcher.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(cli.stream).toHaveBeenCalledWith([
      "workspace",
      "watch",
      "--exit-with-stdin",
    ])

    stdout.write(
      '{"kind":"workspace","schemaVersion":1,"workspace":{"id":"a","context":"default","state":"Running"}}\n{"kind":"synced","schemaVersion":1}\n',
    )
    await vi.advanceTimersByTimeAsync(0)
    expect(workspaces[0].status).toBe("Running")

    cli.runRaw.mockClear()
    await vi.advanceTimersByTimeAsync(30_000)
    expect(cli.runRaw).not.toHaveBeenCalled()

    child.emit("close", 1)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(cli.runRaw).toHaveBeenCalled()
    watcher.stop()
  })
})

describe("Watcher.reload", () => {
  it("reports machine and context failures, then clears them on recovery", async () => {
    const send = vi.fn()
    let broken = true
    const cli = {
      run: vi.fn(async (args: string[]) => {
        if (broken && (args[0] === "machine" || args[0] === "context"))
          throw new Error("spawn devsy ENOENT")
        return args[0] === "provider" ? {} : []
      }),
    }
    const watcher = new Watcher({
      cli: cli as never,
      state: new DaemonState(),
      getMainWindow: (() => ({
        isDestroyed: () => false,
        webContents: { send },
      })) as never,
      providerJobs: { snapshot: () => ({}) } as never,
      workspaceJobs: new WorkspaceJobs(),
    })
    const last = (channel: string) =>
      send.mock.calls.filter(([name]) => name === channel).at(-1)?.[1]

    await watcher.reload()
    for (const channel of ["machines-changed", "contexts-changed"])
      expect(last(channel).loadError).toContain("could not be started")

    broken = false
    await watcher.reload()
    for (const channel of ["machines-changed", "contexts-changed"])
      expect(last(channel).loadError).toBeUndefined()
  })
})
