import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { backoffDelay, createGatewayPoller } from "./gateway-poller.js"

interface Deferred<T> {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (err: unknown) => void
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe("backoffDelay", () => {
  it("doubles per failure and stops at the cap", () => {
    expect(backoffDelay(3000, 0, 30000)).toBe(3000)
    expect(backoffDelay(3000, 1, 30000)).toBe(6000)
    expect(backoffDelay(3000, 2, 30000)).toBe(12000)
    expect(backoffDelay(3000, 5, 30000)).toBe(30000)
  })
})

describe("createGatewayPoller", () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it("reads immediately, then on the interval", async () => {
    const fetch = vi.fn(async () => "ok")
    const onResult = vi.fn()
    const poller = createGatewayPoller({ fetch, onResult, intervalMs: 3000 })
    poller.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(onResult).toHaveBeenCalledWith("ok")
    await vi.advanceTimersByTimeAsync(2999)
    expect(fetch).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(fetch).toHaveBeenCalledTimes(2)
    poller.stop()
  })

  it("keeps one request in flight", async () => {
    const pending = deferred<string>()
    const fetch = vi.fn(() => pending.promise)
    const poller = createGatewayPoller({
      fetch,
      onResult: vi.fn(),
      intervalMs: 1000,
    })
    poller.start()
    await vi.advanceTimersByTimeAsync(10_000)
    expect(fetch).toHaveBeenCalledTimes(1)
    pending.resolve("late")
    await vi.advanceTimersByTimeAsync(0)
    await vi.advanceTimersByTimeAsync(1000)
    expect(fetch).toHaveBeenCalledTimes(2)
    poller.stop()
  })

  it("backs off after errors and resets after a success", async () => {
    let fail = true
    const fetch = vi.fn(async () => {
      if (fail) throw new Error("down")
      return "ok"
    })
    const onError = vi.fn()
    const onResult = vi.fn()
    const poller = createGatewayPoller({
      fetch,
      onResult,
      onError,
      intervalMs: 1000,
      maxBackoffMs: 8000,
    })
    poller.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(onError).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1999)
    expect(fetch).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(fetch).toHaveBeenCalledTimes(2)
    fail = false
    await vi.advanceTimersByTimeAsync(4000)
    expect(fetch).toHaveBeenCalledTimes(3)
    expect(onResult).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1000)
    expect(fetch).toHaveBeenCalledTimes(4)
    poller.stop()
  })

  it("stops polling while the document is hidden and reads again when visible", async () => {
    let visible = true
    const fetch = vi.fn(async () => "ok")
    const poller = createGatewayPoller({
      fetch,
      onResult: vi.fn(),
      intervalMs: 1000,
      isVisible: () => visible,
    })
    poller.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(1)
    visible = false
    document.dispatchEvent(new Event("visibilitychange"))
    await vi.advanceTimersByTimeAsync(10_000)
    expect(fetch).toHaveBeenCalledTimes(1)
    visible = true
    document.dispatchEvent(new Event("visibilitychange"))
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(2)
    poller.stop()
  })

  it("aborts the request and drops its result on stop, without any other call", async () => {
    const pending = deferred<string>()
    let signal: AbortSignal | undefined
    const fetch = vi.fn((s: AbortSignal) => {
      signal = s
      return pending.promise
    })
    const onResult = vi.fn()
    const onError = vi.fn()
    const poller = createGatewayPoller({ fetch, onResult, onError })
    poller.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(signal?.aborted).toBe(false)
    poller.stop()
    expect(signal?.aborted).toBe(true)
    pending.resolve("stale")
    await vi.advanceTimersByTimeAsync(60_000)
    expect(onResult).not.toHaveBeenCalled()
    expect(onError).not.toHaveBeenCalled()
    expect(fetch).toHaveBeenCalledTimes(1)
  })

  it("drops an older response when a refresh supersedes it", async () => {
    const first = deferred<string>()
    const second = deferred<string>()
    const signals: AbortSignal[] = []
    const queue = [first, second]
    const fetch = vi.fn((s: AbortSignal) => {
      signals.push(s)
      return (queue.shift() as Deferred<string>).promise
    })
    const onResult = vi.fn()
    const poller = createGatewayPoller({ fetch, onResult })
    poller.start()
    await vi.advanceTimersByTimeAsync(0)
    poller.refresh()
    expect(signals[0].aborted).toBe(true)
    expect(signals[1].aborted).toBe(false)
    second.resolve("new")
    await vi.advanceTimersByTimeAsync(0)
    first.resolve("old")
    await vi.advanceTimersByTimeAsync(0)
    expect(onResult.mock.calls).toEqual([["new"]])
    poller.stop()
  })

  it("lets two pollers run and stop independently", async () => {
    const a = vi.fn(async () => "a")
    const b = vi.fn(async () => "b")
    const pollerA = createGatewayPoller({
      fetch: a,
      onResult: vi.fn(),
      intervalMs: 1000,
    })
    const pollerB = createGatewayPoller({
      fetch: b,
      onResult: vi.fn(),
      intervalMs: 1000,
    })
    pollerA.start()
    pollerB.start()
    await vi.advanceTimersByTimeAsync(0)
    pollerA.stop()
    await vi.advanceTimersByTimeAsync(3000)
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(4)
    pollerB.stop()
  })
})
