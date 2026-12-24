import type { ExpiryChoice, ExpiryPrompt } from "../shared/expiry.js"

export const WARN_BEFORE_MS = 30 * 60 * 1000
export const MIN_NOTICE_MS = 5 * 60 * 1000
export const LATE_LIMIT_MS = 5 * 60 * 1000

export interface ExpiringWorkspace {
  id: string
  expiresAt?: string
  onExpiry?: string
  imported?: boolean
}

export interface ExpiryGuardDeps {
  workspaces: () => ExpiringWorkspace[]
  prune: (workspaceId: string, stopOnly: boolean) => Promise<unknown>
  extend: (workspaceId: string, onExpiry: string) => Promise<unknown>
  hasOpenSession: (workspaceId: string) => boolean
  closeSessions: (workspaceId: string) => void | Promise<void>
  announce: (prompt: ExpiryPrompt) => boolean
  changed: (prompts: ExpiryPrompt[]) => void
  onError: (error: unknown) => void
  now?: () => number
}

interface Tracked {
  expiresAt: string
  warnedAt?: number
  asked: boolean
  prompt?: ExpiryPrompt
}

export class ExpiryGuard {
  private tracked = new Map<string, Tracked>()
  private busy = new Set<string>()
  private now: () => number

  constructor(private deps: ExpiryGuardDeps) {
    this.now = deps.now ?? Date.now
  }

  prompts(): ExpiryPrompt[] {
    return [...this.tracked.values()].flatMap((entry) =>
      entry.prompt ? [entry.prompt] : [],
    )
  }

  async tick(): Promise<void> {
    const before = JSON.stringify(this.prompts())
    const workspaces = this.deps.workspaces().filter((ws) => ws.expiresAt)
    const ids = new Set(workspaces.map((ws) => ws.id))
    for (const id of this.tracked.keys()) {
      if (!ids.has(id)) this.tracked.delete(id)
    }
    await Promise.all(workspaces.map((ws) => this.check(ws)))
    this.publish(before)
  }

  async resolve(workspaceId: string, choice: ExpiryChoice): Promise<void> {
    const before = JSON.stringify(this.prompts())
    const entry = this.tracked.get(workspaceId)
    const ws = this.deps.workspaces().find((w) => w.id === workspaceId)
    if (!entry || !ws) return
    if (choice === "dismiss") {
      entry.prompt = undefined
    } else if (choice === "extend") {
      await this.exclusive(workspaceId, async () => {
        await this.deps.extend(workspaceId, ws.onExpiry ?? "stop")
        this.tracked.delete(workspaceId)
      })
    } else if (entry.prompt && entry.prompt.kind !== "expiring") {
      await this.exclusive(workspaceId, async () => {
        await this.deps.closeSessions(workspaceId)
        await this.deps.prune(workspaceId, false)
        entry.prompt = undefined
      })
    }
    this.publish(before)
  }

  private async check(ws: ExpiringWorkspace): Promise<void> {
    const expiresAt = ws.expiresAt as string
    let entry = this.tracked.get(ws.id)
    if (entry?.expiresAt !== expiresAt) {
      entry = { expiresAt, asked: false }
      this.tracked.set(ws.id, entry)
    }
    const remaining = Date.parse(expiresAt) - this.now()
    const deletes = ws.onExpiry === "delete" && !ws.imported

    if (remaining > 0) {
      if (deletes && remaining <= WARN_BEFORE_MS && !entry.warnedAt) {
        const prompt = this.prompt(ws.id, expiresAt, "expiring")
        entry.prompt = prompt
        if (this.deps.announce(prompt)) entry.warnedAt = this.now()
      }
      return
    }
    if (!deletes) {
      await this.run(ws.id, false)
      return
    }
    if (entry.asked) return

    const open = this.deps.hasOpenSession(ws.id)
    const noticed =
      entry.warnedAt !== undefined &&
      Date.parse(expiresAt) - entry.warnedAt >= MIN_NOTICE_MS &&
      -remaining <= LATE_LIMIT_MS
    if (!open && noticed) {
      entry.prompt = undefined
      await this.run(ws.id, false)
      return
    }
    if (!open && !(await this.run(ws.id, true))) return
    entry.asked = true
    entry.prompt = this.prompt(
      ws.id,
      expiresAt,
      open ? "open-session" : "expired",
    )
    this.deps.announce(entry.prompt)
  }

  private prompt(
    workspaceId: string,
    expiresAt: string,
    kind: ExpiryPrompt["kind"],
  ): ExpiryPrompt {
    return { workspaceId, expiresAt, kind }
  }

  private async run(workspaceId: string, stopOnly: boolean): Promise<boolean> {
    try {
      return await this.exclusive(workspaceId, () =>
        this.deps.prune(workspaceId, stopOnly),
      )
    } catch (error) {
      this.deps.onError(error)
      return false
    }
  }

  private async exclusive(
    workspaceId: string,
    action: () => Promise<unknown>,
  ): Promise<boolean> {
    if (this.busy.has(workspaceId)) return false
    this.busy.add(workspaceId)
    try {
      await action()
      return true
    } finally {
      this.busy.delete(workspaceId)
    }
  }

  private publish(before: string): void {
    const prompts = this.prompts()
    if (JSON.stringify(prompts) !== before) this.deps.changed(prompts)
  }
}
