import { beforeEach, describe, expect, it, vi } from "vitest"
import {
  type ExpiringWorkspace,
  ExpiryGuard,
  type ExpiryGuardDeps,
} from "../expiry-guard.js"

const start = Date.parse("2030-01-01T12:00:00Z")
const minute = 60_000
const at = (minutes: number) => new Date(start + minutes * minute).toISOString()

let clock = start
let list: ExpiringWorkspace[] = []

function setup(overrides: Partial<ExpiryGuardDeps> = {}) {
  const deps = {
    workspaces: () => list,
    prune: vi.fn().mockResolvedValue(undefined),
    extend: vi.fn().mockResolvedValue(undefined),
    hasOpenSession: vi.fn().mockReturnValue(false),
    closeSessions: vi.fn(),
    announce: vi.fn().mockReturnValue(true),
    changed: vi.fn(),
    onError: vi.fn(),
    now: () => clock,
    ...overrides,
  }
  return { deps, guard: new ExpiryGuard(deps) }
}

const deleting = (minutes: number): ExpiringWorkspace => ({
  id: "ws",
  expiresAt: at(minutes),
  onExpiry: "delete",
})

async function tickAt(guard: ExpiryGuard, minutes: number) {
  clock = start + minutes * minute
  await guard.tick()
}

describe("expiry guard", () => {
  beforeEach(() => {
    clock = start
    list = []
  })

  it("stops an expired stop workspace without asking", async () => {
    list = [{ id: "ws", expiresAt: at(-60), onExpiry: "stop" }]
    const { deps, guard } = setup()
    await guard.tick()
    expect(deps.prune).toHaveBeenCalledWith("ws", false)
    expect(guard.prompts()).toEqual([])
  })

  it("warns ahead of a deletion and then deletes", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup()
    await guard.tick()
    expect(guard.prompts()[0].kind).toBe("expiring")
    expect(deps.prune).not.toHaveBeenCalled()
    await tickAt(guard, 20)
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", false)
  })

  it("stops and asks about a workspace already past its time at launch", async () => {
    list = [deleting(-60)]
    const { deps, guard } = setup()
    await guard.tick()
    await tickAt(guard, 60)
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", true)
    expect(guard.prompts()[0].kind).toBe("expired")
  })

  it("never deletes after a dismissed question", async () => {
    list = [deleting(-60)]
    const { deps, guard } = setup()
    await guard.tick()
    await guard.resolve("ws", "dismiss")
    await tickAt(guard, 10)
    expect(deps.prune).not.toHaveBeenCalledWith("ws", false)
    expect(guard.prompts()).toEqual([])
  })

  it("deletes once the question is confirmed", async () => {
    list = [deleting(-60)]
    const { deps, guard } = setup()
    await guard.tick()
    await guard.resolve("ws", "delete")
    expect(deps.closeSessions).toHaveBeenCalledWith("ws")
    expect(deps.prune).toHaveBeenLastCalledWith("ws", false)
  })

  it("asks when the warning came too late to be seen", async () => {
    list = [deleting(2)]
    const { deps, guard } = setup()
    await guard.tick()
    await tickAt(guard, 2)
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", true)
  })

  it("asks when the warning could not be shown", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup({
      announce: vi.fn().mockReturnValue(false),
    })
    await guard.tick()
    await tickAt(guard, 20)
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", true)
  })

  it("asks when the computer slept past the expiry", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup()
    await guard.tick()
    await tickAt(guard, 90)
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", true)
  })

  it("leaves a workspace with an open session alone and asks", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup({
      hasOpenSession: vi.fn().mockReturnValue(true),
    })
    await guard.tick()
    await tickAt(guard, 20)
    expect(deps.prune).not.toHaveBeenCalled()
    expect(guard.prompts()[0].kind).toBe("open-session")
  })

  it("extends and keeps the chosen action", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup()
    await guard.tick()
    await guard.resolve("ws", "extend")
    expect(deps.extend).toHaveBeenCalledWith("ws", "delete")
    expect(guard.prompts()).toEqual([])
  })

  it("does not delete from a warning before the time", async () => {
    list = [deleting(20)]
    const { deps, guard } = setup()
    await guard.tick()
    await guard.resolve("ws", "delete")
    expect(deps.prune).not.toHaveBeenCalled()
  })

  it("asks again after a restart", async () => {
    list = [deleting(-60)]
    await setup().guard.tick()
    const { deps, guard } = setup()
    await guard.tick()
    expect(deps.prune).toHaveBeenCalledExactlyOnceWith("ws", true)
  })
})
