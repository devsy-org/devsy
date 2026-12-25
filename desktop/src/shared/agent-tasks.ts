import type { TrayNotificationLevel } from "./app-settings.js"

export type StateTone = "active" | "good" | "attention" | "bad" | "idle"

export type AgentTaskStatus =
  | "running"
  | "waiting"
  | "done"
  | "failed"
  | "no_login"
  | "stopped"
  | "interrupted"

export const OWN_WAITING_EXIT = 3

export interface AgentTask {
  workspace: string
  name: string
  agent?: string
  task: string
  status: AgentTaskStatus
  turn: number
  question?: string
  lastOutput?: string
  error?: string
  started: string
  agentSeconds?: number
  files: number
  added: number
  removed: number
  discarded?: boolean
  kept?: boolean
  stale?: boolean
}

export interface AgentTaskList {
  tasks: AgentTask[]
}

export interface AgentTaskStartRequest {
  workspace: string
  task: string
  agent: string
  name: string
}

const STATES: Record<AgentTaskStatus, { label: string; tone: StateTone }> = {
  running: { label: "Working", tone: "active" },
  waiting: { label: "Needs an answer", tone: "attention" },
  done: { label: "Finished", tone: "good" },
  failed: { label: "Failed", tone: "bad" },
  no_login: { label: "Not signed in", tone: "attention" },
  stopped: { label: "Stopped", tone: "idle" },
  interrupted: { label: "Interrupted", tone: "attention" },
}

export function presentAgentTask(task: Pick<AgentTask, "status">): {
  label: string
  tone: StateTone
} {
  return STATES[task.status] ?? { label: task.status, tone: "idle" }
}

export function needsReview(task: AgentTask): boolean {
  return (
    task.status === "done" && !task.discarded && !task.kept && task.files > 0
  )
}

export function latestTasks(tasks: AgentTask[]): Record<string, AgentTask> {
  const latest: Record<string, AgentTask> = {}
  for (const task of tasks) {
    const known = latest[task.workspace]
    if (!known || Date.parse(task.started) > Date.parse(known.started))
      latest[task.workspace] = task
  }
  return latest
}

const NOTICES: Partial<Record<AgentTaskStatus, string>> = {
  waiting: "needs an answer",
  done: "finished",
  failed: "failed",
  no_login: "is not signed in",
  interrupted: "was interrupted",
}

export function agentTaskNotices(
  previous: AgentTask[],
  current: AgentTask[],
  level: TrayNotificationLevel,
): { workspace: string; body: string }[] {
  if (level === "off") return []
  return current.flatMap((task) => {
    const before = previous.find(
      (entry) =>
        entry.workspace === task.workspace &&
        entry.name === task.name &&
        entry.started === task.started,
    )
    const notice = NOTICES[task.status]
    if (!before || !notice) return []
    const moved = before.status === "running" || task.turn > before.turn
    if (!moved) return []
    return [
      {
        workspace: task.workspace,
        body: `${task.workspace}: the agent ${notice} (${task.name})`,
      },
    ]
  })
}

export function suggestTaskName(task: string, taken: string[]): string {
  const words = task
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, " ")
    .trim()
    .split(" ")
    .filter(Boolean)
    .slice(0, 3)
  const base = (words.join("-") || "task").slice(0, 24)
  if (!taken.includes(base)) return base
  for (let n = 2; n < 100; n++) {
    if (!taken.includes(`${base}-${n}`)) return `${base}-${n}`
  }
  return `${base.slice(0, 16)}-${Date.now()}`
}
