import { readFileSync, renameSync, writeFileSync } from "node:fs"
import {
  type AgentTask,
  type AgentTaskList,
  agentTaskNotices,
} from "../shared/agent-tasks.js"
import type { TrayNotificationLevel } from "../shared/app-settings.js"
import type { CliRunner } from "./cli.js"

type Reported = AgentTask & { unreachable?: string }

const BUSY_MS = 15_000
const IDLE_MS = 60_000

export interface AgentTaskMonitorDeps {
  cli: CliRunner
  file: string
  getLevel: () => TrayNotificationLevel
  isAppFocused: () => boolean
  notify: (workspace: string, body: string) => void
  broadcast: (list: AgentTaskList) => void
}

export function mergeTasks(
  known: AgentTask[],
  reported: Reported[],
): AgentTask[] {
  return reported.flatMap((entry) => {
    if (!entry.unreachable) return [entry]
    return known
      .filter((task) => task.workspace === entry.workspace)
      .map((task) => ({ ...task, stale: true }))
  })
}

interface PollUpdates {
  touched: Set<string>
  listed?: Set<string>
}

export class AgentTaskMonitor {
  private list: AgentTaskList = { tasks: [] }
  private context = ""
  private contextRevision = 0
  private pollUpdates: PollUpdates | undefined
  private timer: ReturnType<typeof setTimeout> | undefined
  private inflight: Promise<void> | undefined
  private stopped = false
  private followed = false

  constructor(private deps: AgentTaskMonitorDeps) {
    try {
      const saved = JSON.parse(readFileSync(deps.file, "utf8")) as AgentTaskList
      if (typeof saved.context === "string" && Array.isArray(saved.tasks))
        this.list = {
          ...saved,
          tasks: saved.tasks.map((task) => ({ ...task, stale: true })),
        }
    } catch {
      return
    }
  }

  snapshot(): AgentTaskList {
    return this.list.context === this.context ? this.list : { tasks: [] }
  }

  start(): void {
    this.stopped = false
    if (this.context) void this.refresh()
  }

  setContext(context: string): void {
    if (this.context === context) return
    this.context = context
    this.contextRevision++
    if (this.list.context === context) this.deps.broadcast(this.list)
    else this.publish({ context, tasks: [] })
    if (!this.stopped) void this.refresh()
  }

  follow(streaming: boolean): void {
    if (this.followed === streaming) return
    this.followed = streaming
    clearTimeout(this.timer)
    if (!streaming && !this.stopped) void this.refresh()
  }

  apply(context: string, workspace: string, reported: Reported[]): void {
    if (context !== this.context) return
    this.pollUpdates?.touched.add(workspace)
    const known = this.list.tasks.filter((task) => task.workspace === workspace)
    const others = this.list.tasks.filter(
      (task) => task.workspace !== workspace,
    )
    this.accept([...others, ...mergeTasks(known, reported)])
  }

  forget(context: string, workspace: string): void {
    this.apply(context, workspace, [])
  }

  retain(context: string, workspaces: string[]): void {
    if (context !== this.context) return
    const listed = new Set(workspaces)
    if (this.pollUpdates) this.pollUpdates.listed = listed
    const tasks = this.list.tasks.filter((task) => listed.has(task.workspace))
    this.publish({ ...this.list, tasks })
  }

  stop(): void {
    this.stopped = true
    clearTimeout(this.timer)
  }

  async refresh(): Promise<void> {
    while (this.inflight) await this.inflight
    this.inflight = this.poll().finally(() => {
      this.inflight = undefined
    })
    await this.inflight
  }

  private async poll(): Promise<void> {
    clearTimeout(this.timer)
    const context = this.context
    if (!context) return
    const revision = this.contextRevision
    const updates: PollUpdates = { touched: new Set() }
    this.pollUpdates = updates
    try {
      const reported = await this.deps.cli.run<Reported[]>([
        "agent",
        "status",
        "--context",
        context,
      ])
      if (revision === this.contextRevision)
        this.acceptPoll(reported ?? [], updates)
    } catch {
      if (revision === this.contextRevision)
        this.publish({
          ...this.list,
          refreshFailed: true,
          tasks: this.list.tasks.map((task) =>
            updates.touched.has(task.workspace)
              ? task
              : { ...task, stale: true },
          ),
        })
    } finally {
      this.pollUpdates = undefined
      const busy = this.list.tasks.some((task) => task.status === "running")
      if (!this.stopped && (!this.followed || busy)) {
        this.timer = setTimeout(
          () => void this.refresh(),
          busy ? BUSY_MS : IDLE_MS,
        )
      }
    }
  }

  private acceptPoll(
    reported: Reported[],
    { touched, listed }: PollUpdates,
  ): void {
    const current = this.list.tasks.filter((task) =>
      touched.has(task.workspace),
    )
    const eligible = reported.filter(
      ({ workspace }) =>
        !touched.has(workspace) && (!listed || listed.has(workspace)),
    )
    this.accept([...current, ...mergeTasks(this.list.tasks, eligible)], false)
  }

  private accept(
    tasks: AgentTask[],
    refreshFailed = this.list.refreshFailed,
  ): void {
    const notices = agentTaskNotices(
      this.list.tasks,
      tasks,
      this.deps.getLevel(),
    )
    this.publish({ ...this.list, tasks, refreshFailed })
    if (!this.deps.isAppFocused())
      for (const notice of notices)
        this.deps.notify(notice.workspace, notice.body)
  }

  private publish(next: AgentTaskList): void {
    const changed = JSON.stringify(next) !== JSON.stringify(this.list)
    this.list = next
    if (!changed) return
    try {
      writeFileSync(`${this.deps.file}.tmp`, JSON.stringify(next))
      renameSync(`${this.deps.file}.tmp`, this.deps.file)
    } catch {
      this.list = next
    }
    this.deps.broadcast(next)
  }
}
