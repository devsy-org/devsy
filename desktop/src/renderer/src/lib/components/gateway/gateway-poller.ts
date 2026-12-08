/**
 * Bounded poller for one gateway reader. One request in flight, a generation
 * counter that drops stale results, and an AbortController per request.
 * stop() cancels this reader only; it never reaches a mutation.
 */

export interface GatewayPollerOptions<T> {
  /** Runs one read. Must honour the signal so stop() can cancel it. */
  fetch: (signal: AbortSignal) => Promise<T>
  /** Called only for a result that is still current. */
  onResult: (value: T) => void
  /** Called only for a failure that is still current. Aborts are not errors. */
  onError?: (err: unknown) => void
  intervalMs?: number
  maxBackoffMs?: number
  /** Injected for tests. Defaults to the document visibility. */
  isVisible?: () => boolean
}

export interface GatewayPoller {
  /** Starts polling and reads immediately when visible. */
  start(): void
  /**
   * Reads now. A request in flight predates the change that called this, so it
   * is aborted and its result dropped. Does nothing when stopped.
   */
  refresh(): void
  /** Drops pending results, aborts the request in flight and clears timers. */
  stop(): void
}

export const DEFAULT_POLL_INTERVAL_MS = 3000
export const DEFAULT_MAX_BACKOFF_MS = 30000

function documentVisible(): boolean {
  return (
    typeof document === "undefined" || document.visibilityState !== "hidden"
  )
}

export function backoffDelay(
  intervalMs: number,
  failures: number,
  maxMs: number,
): number {
  if (failures <= 0) return intervalMs
  return Math.min(intervalMs * 2 ** failures, maxMs)
}

export function createGatewayPoller<T>(
  options: GatewayPollerOptions<T>,
): GatewayPoller {
  const intervalMs = options.intervalMs ?? DEFAULT_POLL_INTERVAL_MS
  const maxBackoffMs = options.maxBackoffMs ?? DEFAULT_MAX_BACKOFF_MS
  const isVisible = options.isVisible ?? documentVisible

  let running = false
  let generation = 0
  let inFlight = false
  let failures = 0
  let timer: ReturnType<typeof setTimeout> | undefined
  let controller: AbortController | undefined

  function clearTimer() {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
  }

  function schedule() {
    clearTimer()
    if (!running || !isVisible()) return
    timer = setTimeout(
      () => void tick(),
      backoffDelay(intervalMs, failures, maxBackoffMs),
    )
  }

  async function tick() {
    clearTimer()
    if (!running || !isVisible()) return
    if (inFlight) return
    inFlight = true
    const mine = generation
    const own = new AbortController()
    controller = own
    try {
      const value = await options.fetch(own.signal)
      if (mine === generation && !own.signal.aborted) {
        failures = 0
        options.onResult(value)
      }
    } catch (err) {
      if (mine === generation && !own.signal.aborted) {
        failures += 1
        options.onError?.(err)
      }
    } finally {
      if (controller === own) controller = undefined
      if (mine === generation) inFlight = false
    }
    if (mine !== generation || !running) return
    schedule()
  }

  function onVisibility() {
    if (!running) return
    if (isVisible()) void tick()
    else clearTimer()
  }

  return {
    start() {
      if (running) return
      running = true
      if (typeof document !== "undefined") {
        document.addEventListener("visibilitychange", onVisibility)
      }
      void tick()
    },
    refresh() {
      if (!running) return
      if (inFlight) {
        generation += 1
        controller?.abort()
        controller = undefined
        inFlight = false
      }
      void tick()
    },
    stop() {
      if (!running) return
      running = false
      generation += 1
      failures = 0
      clearTimer()
      controller?.abort()
      controller = undefined
      inFlight = false
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibility)
      }
    },
  }
}
