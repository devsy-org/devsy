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

export class AgentTaskMonitor {
  private list: AgentTaskList = { tasks: [] }
  private timer: ReturnType<typeof setTimeout> | undefined
  private inflight: Promise<void> | undefined
  private stopped = false
  private followed = false

  constructor(private deps: AgentTaskMonitorDeps) {
    try {
      const saved = JSON.parse(readFileSync(deps.file, "utf8")) as AgentTaskList
      if (Array.isArray(saved.tasks)) this.list = saved
    } catch {
      return
    }
  }

  snapshot(): AgentTaskList {
    return this.list
  }

  start(): void {
    this.stopped = false
    void this.refresh()
  }

  follow(streaming: boolean): void {
    if (this.followed === streaming) return
    this.followed = streaming
    clearTimeout(this.timer)
    if (!streaming && !this.stopped) void this.refresh()
  }

  apply(workspace: string, reported: Reported[]): void {
    const known = this.list.tasks.filter((task) => task.workspace === workspace)
    const others = this.list.tasks.filter(
      (task) => task.workspace !== workspace,
    )
    this.accept([...others, ...mergeTasks(known, reported)])
  }

  forget(workspace: string): void {
    this.apply(workspace, [])
  }

  retain(workspaces: string[]): void {
    const listed = new Set(workspaces)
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
    try {
      const reported = await this.deps.cli.run<Reported[]>(["agent", "status"])
      this.accept(mergeTasks(this.list.tasks, reported ?? []))
    } catch {
      this.publish(this.list)
    } finally {
      if (!this.stopped && !this.followed) {
        const busy = this.list.tasks.some((task) => task.status === "running")
        this.timer = setTimeout(
          () => void this.refresh(),
          busy ? BUSY_MS : IDLE_MS,
        )
      }
    }
  }

  private accept(tasks: AgentTask[]): void {
    const notices = agentTaskNotices(
      this.list.tasks,
      tasks,
      this.deps.getLevel(),
    )
    this.publish({ ...this.list, tasks })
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
