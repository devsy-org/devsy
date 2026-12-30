import type { PaletteItem } from "$lib/stores/command-palette.js"
import type { InboxItem } from "$lib/stores/inbox.js"
import { workspaceRoute } from "$shared/app-route.js"

export const DECISION_CATEGORY = "Decisions"
const SHORTLIST_SIZE = 3
const TASK_PURPOSE = {
  question: "Answer",
  changes: "Review",
  problem: "Inspect failed task",
} as const

interface DecisionContext {
  active: string
  tasks?: string
}

function taskDecision(
  item: InboxItem,
  context: DecisionContext,
): PaletteItem | undefined {
  const { task, workspace, kind } = item
  if (
    context.tasks !== context.active ||
    !task ||
    task.stale ||
    task.workspace !== workspace?.id
  )
    return
  if (kind === "working" || kind === "expiry") return
  return {
    category: DECISION_CATEGORY,
    id: JSON.stringify([context.active, workspace.id, "task", task.name]),
    label: `${TASK_PURPOSE[kind]} ${task.name}`,
    description: workspaceIdentity(item.title, workspace.id),
    href: `${workspaceRoute(workspace.id)}?${new URLSearchParams({
      tab: "activity",
      context: context.active,
      task: task.name,
    })}`,
  }
}

function workspaceIdentity(label: string, id: string): string {
  return label === id ? id : `${label} (${id})`
}

function decisionItem(
  item: InboxItem,
  context: DecisionContext,
): PaletteItem | undefined {
  if (item.group !== "waiting" && item.group !== "review") return
  const { workspace } = item
  if (!workspace && item.href.startsWith("/compare/")) {
    return {
      category: DECISION_CATEGORY,
      id: JSON.stringify([context.active, "comparison", item.title]),
      label:
        item.kind === "question"
          ? "Open comparison question"
          : "Review comparison",
      description: item.title,
      href: item.href,
    }
  }
  if (workspace?.context !== context.active) return
  if (item.task) return taskDecision(item, context)
  if (item.action !== "View output") return
  return {
    category: DECISION_CATEGORY,
    id: JSON.stringify([context.active, workspace.id, "setup"]),
    label: "View failed setup",
    description: workspaceIdentity(item.title, workspace.id),
    href: item.href,
  }
}

export function paletteDecisions(
  items: readonly InboxItem[],
  context: DecisionContext,
  query: string,
): PaletteItem[] {
  const decisions: PaletteItem[] = []
  if (!context.active) return decisions
  const limit = query.trim() ? Infinity : SHORTLIST_SIZE
  for (const item of items) {
    const decision = decisionItem(item, context)
    if (decision) decisions.push(decision)
    if (decisions.length === limit) break
  }
  return decisions
}
