import { describe, expect, it } from "vitest"
import type { InboxItem } from "$lib/stores/inbox.js"
import { paletteDecisions } from "./paletteDecisions.js"

const context = { active: "work", tasks: "work" }
const workspace = { id: "api-dev", context: "work", displayName: "API" }
const task: InboxItem = {
  key: "contains a private question",
  group: "waiting",
  kind: "question",
  title: "API",
  detail: "private question",
  note: "private prompt",
  href: "/workspaces/api-dev",
  action: "Open",
  workspace,
  task: {
    workspace: "api-dev",
    name: "test-runner",
    status: "waiting",
    started: "2026-01-01T00:00:00Z",
    turn: 1,
    task: "private prompt",
    question: "private question",
    options: ["private answer"],
    files: 0,
    added: 0,
    removed: 0,
  },
}
const setup: InboxItem = {
  key: "setup-api-dev",
  group: "waiting",
  kind: "problem",
  title: "API",
  detail: "private setup details",
  href: "/workspaces/api-dev?tab=logs&context=work&run=11111111-1111-4111-8111-111111111111&invocation=a1111111-0000-4000-8000-000000000001",
  action: "View output",
  workspace,
}
const comparison: InboxItem = {
  key: "compare-docs",
  group: "review",
  kind: "changes",
  title: "docs",
  detail: "private comparison details",
  href: "/compare/docs",
  action: "Open",
}

describe("palette decisions", () => {
  it("offers only navigation and uses names rather than inbox content", () => {
    const decisions = paletteDecisions([task, setup, comparison], context, "")
    expect(decisions).toMatchObject([
      {
        label: "Answer test-runner",
        description: "API (api-dev)",
        href: "/workspaces/api-dev?tab=activity&context=work&task=test-runner",
      },
      {
        label: "View failed setup",
        description: "API (api-dev)",
        href: setup.href,
      },
      {
        label: "Review comparison",
        description: "docs",
        href: "/compare/docs",
      },
    ])
    expect(decisions.every((decision) => !decision.action)).toBe(true)
    expect(JSON.stringify(decisions)).not.toContain("private")
  })

  it("preserves inbox order and only caps the list when the query is blank", () => {
    const pending = {
      ...comparison,
      title: "greeting",
      href: "/compare/greeting",
      group: "waiting",
      kind: "question",
    } satisfies InboxItem
    const items = [task, setup, comparison, pending]
    expect(
      paletteDecisions(items, context, "  ").map(({ href }) => href),
    ).toEqual([
      "/workspaces/api-dev?tab=activity&context=work&task=test-runner",
      setup.href,
      comparison.href,
    ])
    expect(paletteDecisions(items, context, "greeting").at(-1)).toMatchObject({
      label: "Open comparison question",
      href: pending.href,
    })
  })

  it("drops stale tasks, other contexts and items without a decision destination", () => {
    const items: InboxItem[] = [
      { ...task, task: task.task && { ...task.task, stale: true } },
      { ...task, group: "working" },
      { ...task, group: "upcoming" },
      { ...setup, action: "Open" },
      { ...setup, workspace: { ...workspace, context: "staging" } },
      comparison,
    ]
    expect(
      paletteDecisions(items, context, "").map(({ href }) => href),
    ).toEqual([comparison.href])
    expect(
      paletteDecisions([task, setup], { active: "staging", tasks: "work" }, ""),
    ).toEqual([])
    expect(
      paletteDecisions(
        [task, setup],
        { active: "work", tasks: "staging" },
        "",
      ).map(({ href }) => href),
    ).toEqual([setup.href])
    expect(paletteDecisions([comparison], { active: "" }, "")).toEqual([])
  })
})
