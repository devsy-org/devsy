import { derived } from "svelte/store"
import type { Workspace } from "$lib/types/index.js"
import { workspaceLabel } from "$lib/utils/workspaceLabel.js"
import { type AgentTask, needsReview } from "$shared/agent-tasks.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import { type Comparison, comparisonNeedsReview } from "$shared/compare.js"
import { friendlyError } from "$shared/friendly-error.js"
import {
  humanPhase,
  presentWorkspaceStatus,
  type WorkspaceJob,
  workspaceFailedHeadline,
  workspaceJobLabel,
} from "$shared/workspace-operation.js"
import { agentTasks, latestAgentTasks } from "./agent-tasks.js"
import { clock } from "./clock.js"
import { comparisons, userWorkspaces } from "./comparisons.js"
import { activeContext } from "./contexts.js"
import { setupFailures } from "./workspace-health.js"
import { workspaceJobs } from "./workspaces.js"

export type InboxGroup = "waiting" | "review" | "working" | "upcoming"

export type InboxKind =
  | "question"
  | "problem"
  | "changes"
  | "working"
  | "expiry"

export interface InboxItem {
  key: string
  group: InboxGroup
  kind: InboxKind
  title: string
  detail: string
  note?: string
  href: string
  action: string
  task?: AgentTask
  workspace?: Workspace
  provider?: string
}

const UPCOMING_MS = 7 * 24 * 60 * 60 * 1000

function comparisonItems(comparison: Comparison): InboxItem[] {
  const names = comparison.candidates.map((candidate) =>
    candidate.provider?.trim(),
  )
  const provider =
    names.length > 0 && names.every((name) => name && name === names[0])
      ? names[0]
      : undefined
  const base = {
    provider,
    key: `compare-${comparison.name}`,
    title: comparison.name,
    note: "Comparing agents",
    href: `/compare/${comparison.name}`,
    action: "Open",
  }
  const waiting = comparison.candidates.find((c) => c.state === "waiting")
  if (waiting)
    return [
      {
        ...base,
        group: "waiting",
        kind: "question",
        detail: `${waiting.id} is waiting for your answer`,
      },
    ]
  if (comparison.running)
    return [
      {
        ...base,
        group: "working",
        kind: "working",
        detail: comparison.options.task,
      },
    ]
  if (!comparisonNeedsReview(comparison)) return []
  return [
    {
      ...base,
      group: "review",
      kind: "changes",
      detail: "Agents finished. Review the results and keep one",
    },
  ]
}

function filesChanged(task: AgentTask): string {
  const files = task.files === 1 ? "1 file" : `${task.files} files`
  return `${files} changed, +${task.added} -${task.removed}`
}

function taskContent(
  task: AgentTask,
): Pick<InboxItem, "group" | "kind" | "detail" | "note"> | undefined {
  if (task.status === "waiting")
    return {
      group: "waiting",
      kind: "question",
      detail: task.question ?? "The agent needs an answer",
      note: task.task,
    }
  if (["failed", "no_login", "interrupted"].includes(task.status))
    return {
      group: "waiting",
      kind: "problem",
      detail:
        task.status === "no_login"
          ? "The agent is not signed in"
          : (task.error ?? "The task did not finish"),
      note: task.task,
    }
  if (task.status === "running")
    return { group: "working", kind: "working", detail: task.task }
  if (!needsReview(task)) return undefined
  return {
    group: "review",
    kind: "changes",
    detail: task.task,
    note: filesChanged(task),
  }
}

function taskItems(ws: Workspace, task: AgentTask): InboxItem[] {
  if (task.discarded) return []
  const content = taskContent(task)
  if (!content) return []
  return [
    {
      ...content,
      key: JSON.stringify([
        "task",
        ws.id,
        task.name,
        task.started,
        task.turn,
        task.questionId,
        task.question,
        !!task.stale,
      ]),
      title: workspaceLabel(ws),
      href: `/workspaces/${ws.id}`,
      action: "Open",
      task,
      workspace: ws,
    },
  ]
}

function workspaceTasks(
  id: string,
  all: AgentTask[],
  latest: AgentTask | undefined,
): AgentTask[] {
  const earlier = all.filter(
    (task) =>
      task.workspace === id &&
      task.status === "waiting" &&
      task.name !== latest?.name,
  )
  return latest ? [latest, ...earlier] : earlier
}

function failedJobItem(ws: Workspace, job: WorkspaceJob): InboxItem {
  const reason = friendlyError(job.failure)?.summary ?? job.error
  const headline = workspaceFailedHeadline(job.activity)
  return {
    key: `job-${ws.id}-${job.commandId}`,
    group: "waiting",
    kind: "problem",
    title: workspaceLabel(ws),
    detail: reason ? `${headline}: ${reason}` : headline,
    href: `/workspaces/${ws.id}`,
    action: "Open",
    workspace: ws,
  }
}

function runningJobItems(ws: Workspace, job?: WorkspaceJob): InboxItem[] {
  if (!job) return []
  const view = presentWorkspaceStatus({ job })
  if (job.state === "reconciling" && job.refreshError && view.recovery) {
    return [
      {
        key: `job-${ws.id}-${job.commandId}`,
        group: "waiting",
        kind: "problem",
        title: workspaceLabel(ws),
        detail: view.recovery.message,
        href: `/workspaces/${ws.id}`,
        action: "Open",
        workspace: ws,
      },
    ]
  }
  if (!view.busy) return []
  const label = workspaceJobLabel(job) ?? "Working"
  const phase = humanPhase(job.phase)
  return [
    {
      key: `job-${ws.id}-${job.commandId}`,
      group: "working",
      kind: "working",
      title: workspaceLabel(ws),
      detail: phase ? `${label}: ${phase}` : label,
      href: `/workspaces/${ws.id}`,
      action: "Open",
      workspace: ws,
    },
  ]
}

function failedStartItems(ws: Workspace, job?: WorkspaceJob): InboxItem[] {
  if (job?.state === "failed") return [failedJobItem(ws, job)]
  const status = ws.status?.toLowerCase()
  if (status !== "failed" && status !== "notfound") return []
  return [
    {
      key: `failed-${ws.id}`,
      group: "waiting",
      kind: "problem",
      title: workspaceLabel(ws),
      detail:
        status === "failed"
          ? "The last start failed"
          : "It has no container. Start it to create one",
      href: `/workspaces/${ws.id}`,
      action: "Open",
      workspace: ws,
    },
  ]
}

function expiryItems(ws: Workspace, now: number): InboxItem[] {
  if (!ws.expiresAt) return []
  const deadline = new Date(ws.expiresAt)
  const left = deadline.getTime() - now
  if (!(left < UPCOMING_MS)) return []
  const verb = ws.onExpiry === "delete" && !ws.imported ? "deleted" : "stopped"
  const days = Math.ceil(left / (24 * 60 * 60 * 1000))
  let detail = "Expired"
  if (days === 1) detail = `Due to be ${verb} within a day`
  if (days > 1) detail = `Due to be ${verb} in ${days} days`
  return [
    {
      key: `expiry-${ws.id}`,
      group: "upcoming",
      kind: "expiry",
      title: workspaceLabel(ws),
      detail,
      note: `Deadline: ${deadline.toLocaleString()}`,
      href: `/workspaces/${ws.id}`,
      action: "Open",
      workspace: ws,
    },
  ]
}

export const inboxItems = derived(
  [
    userWorkspaces,
    agentTasks,
    latestAgentTasks,
    activeContext,
    setupFailures,
    comparisons,
    workspaceJobs,
    clock,
  ],
  ([
    $workspaces,
    $all,
    $latest,
    $context,
    $setup,
    $comparisons,
    $jobs,
    now,
  ]) => {
    const items = $workspaces.flatMap((ws) => {
      const failure = $setup[ws.id]
      const setup: InboxItem[] = failure
        ? [
            {
              key: `setup-${ws.id}`,
              group: "waiting",
              kind: "problem",
              title: workspaceLabel(ws),
              detail: `${failure.hook} failed, so setup did not finish`,
              href: workspaceLogsRoute(ws.id, {
                context: ws.context ?? "default",
                runId: failure.runId,
                invocationId: failure.invocationId,
              }),
              action: "View output",
              workspace: ws,
            },
          ]
        : []
      return [
        ...failedStartItems(ws, $jobs[ws.id]),
        ...runningJobItems(ws, $jobs[ws.id]),
        ...($all.context && $context && $all.context !== $context
          ? []
          : workspaceTasks(ws.id, $all.tasks, $latest[ws.id]).flatMap((task) =>
              taskItems(ws, task),
            )),
        ...setup,
        ...expiryItems(ws, now),
      ]
    })
    return [...items, ...$comparisons.flatMap(comparisonItems)]
  },
)

export const inboxCount = derived(
  inboxItems,
  ($items) =>
    $items.filter((i) => i.group === "waiting" || i.group === "review").length,
)
