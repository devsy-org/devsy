import type { TrayNotificationLevel } from "./app-settings.js"
import type { CompareTone } from "./compare.js"

export type AgentTaskStatus =
  | "running"
  | "waiting"
  | "done"
  | "failed"
  | "no_login"
  | "stopped"
  | "interrupted"

export const OWN_WAITING_EXIT = 3

export interface AgentTaskReview {
  state: Pick<AgentTask, "name" | "started" | "turn" | "status">
  id?: string
  diff: string
}

export function completeAgentReview(
  review: AgentTaskReview,
  task: AgentTask,
): boolean {
  return (
    !!review &&
    typeof review.id === "string" &&
    review.id.length > 0 &&
    typeof review.diff === "string" &&
    new TextEncoder().encode(review.diff).length <= 200 * 1024 &&
    !!review.state &&
    review.state.name === task.name &&
    review.state.started === task.started &&
    review.state.turn === task.turn &&
    review.state.status === task.status
  )
}

export interface AgentTask {
  workspace: string
  name: string
  agent?: string
  task: string
  status: AgentTaskStatus
  turn: number
  question?: string
  questionId?: string
  options?: string[]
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
  context?: string
  tasks: AgentTask[]
  refreshFailed?: boolean
}

export interface AgentTaskSetupGuard {
  context: string
  workspaceUid: string
  runId: string
}

export interface AgentTaskStartRequest {
  workspace: string
  task: string
  agent: string
  name: string
  setup?: AgentTaskSetupGuard
}

const STATES: Record<AgentTaskStatus, { label: string; tone: CompareTone }> = {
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
  tone: CompareTone
} {
  return STATES[task.status] ?? { label: task.status, tone: "idle" }
}

export function agentOptionLabel(option: string): string {
  const label = option.trim().replace(/\s+/gu, " ")
  if (label.length <= 300) return label
  const characters = [...label]
  return characters.length <= 300
    ? label
    : `${characters.slice(0, 300).join("")}...`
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
