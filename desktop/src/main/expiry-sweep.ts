export interface ExpiringWorkspace {
  expiresAt?: string
}

export function createExpirySweep(deps: {
  workspaces: () => ExpiringWorkspace[]
  prune: () => Promise<unknown>
  onError: (error: unknown) => void
  now?: () => number
}): () => Promise<void> {
  const now = deps.now ?? Date.now
  let running = false
  return async () => {
    if (running) return
    const due = deps
      .workspaces()
      .some((ws) => ws.expiresAt && Date.parse(ws.expiresAt) <= now())
    if (!due) return
    running = true
    try {
      await deps.prune()
    } catch (error) {
      deps.onError(error)
    } finally {
      running = false
    }
  }
}
