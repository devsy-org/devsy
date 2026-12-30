import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import type { AgentTask } from "../src/shared/agent-tasks.js"
import type { Comparison } from "../src/shared/compare.js"
import { launchApp, resetMockState } from "./electron-app.js"

let app: ElectronApplication
let page: Page

test.describe("Quick workspace actions", () => {
  test.beforeAll(async () => {
    resetMockState()
    ;({ app, page } = await launchApp())
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
  })

  test.afterAll(async () => {
    await app.close()
  })

  test("stops and starts a workspace from its row", async () => {
    const row = page.locator("tbody tr").filter({ hasText: "test-workspace" })

    await row.getByRole("button", { name: "Stop test-workspace" }).click()
    await expect(row).toContainText("Stopped", { timeout: 15000 })

    await row.getByRole("button", { name: "Start test-workspace" }).click()
    await expect(row).toContainText("Running", { timeout: 15000 })
    await expect(page).toHaveURL(/#\/workspaces$/)
  })

  test("runs a workspace action from the command palette", async () => {
    const row = page.locator("tbody tr").filter({ hasText: "test-workspace" })

    await page.keyboard.press("ControlOrMeta+k")
    await page.keyboard.type("stop test")
    await expect(
      page.getByRole("option", { name: "Stop test-workspace" }),
    ).toBeVisible()
    await page.keyboard.press("Enter")

    await expect(row).toContainText("Stopped", { timeout: 15000 })
  })
})

function seedDecisions(directory: string) {
  const question: AgentTask = {
    workspace: "test-workspace",
    name: "greeting",
    task: "Private task prompt",
    status: "waiting",
    question: "Private question text",
    options: ["Private answer option"],
    turn: 1,
    started: "2026-01-02T00:00:00Z",
    files: 0,
    added: 0,
    removed: 0,
  }
  const tasks: AgentTask[] = [
    question,
    { ...question, name: "wording", started: "2026-01-01T00:00:00Z" },
    { ...question, name: "earlier", started: "2025-12-31T00:00:00Z" },
    {
      ...question,
      name: "docs",
      status: "done",
      started: "2026-01-03T00:00:00Z",
      files: 1,
    },
  ]
  const comparison: Comparison = {
    name: "greeting-race",
    created: "2026-01-03T00:00:00Z",
    options: {
      task: "Private comparison prompt",
      agents: [],
      tries: 1,
      source: "/example",
    },
    candidates: [{ id: "codex", agent: "codex", try: 1, state: "changed" }],
  }
  writeFileSync(join(directory, "devsy-mock-agent.json"), JSON.stringify(tasks))
  writeFileSync(
    join(directory, "devsy-mock-compare.json"),
    JSON.stringify({ comparisons: { [comparison.name]: comparison } }),
  )
}

async function launchWithDecisions(directory: string) {
  seedDecisions(directory)
  const key = process.platform === "win32" ? "TEMP" : "TMPDIR"
  const previous = process.env[key]
  process.env[key] = directory
  try {
    return await launchApp()
  } finally {
    if (previous === undefined) delete process.env[key]
    else process.env[key] = previous
  }
}

test("finds pending decisions by keyboard and opens the relevant views", async () => {
  const directory = mkdtempSync(join(tmpdir(), "actions-"))
  try {
    const { app, page } = await launchWithDecisions(directory)
    try {
      await page.getByText("View output", { exact: true }).first().waitFor()
      const start = page.url()
      await page.keyboard.press("ControlOrMeta+k")
      const palette = page.getByRole("dialog", { name: "Command Palette" })
      const search = palette.getByRole("combobox")
      const decisions = palette
        .getByRole("group", { name: "Decisions" })
        .getByRole("option")
      await expect(search).toBeFocused()
      await expect(decisions).toHaveCount(3)
      await expect(decisions.nth(0)).toHaveAccessibleName(
        "Review docs test-workspace",
      )
      await expect(decisions.nth(1)).toHaveAccessibleName(
        "Answer greeting test-workspace",
      )
      await expect(decisions.nth(2)).toHaveAccessibleName(
        "Answer wording test-workspace",
      )
      await expect(page).toHaveURL(start)
      await expect(palette).not.toContainText("Private")

      await search.press("Home")
      await search.press("ArrowDown")
      await expect(decisions.nth(1)).toHaveAttribute("aria-selected", "true")
      await search.press("Enter")
      await expect(page).toHaveURL(
        /#\/workspaces\/test-workspace\?tab=activity&context=default&task=greeting$/,
      )
      await expect(page.getByRole("tab", { name: "Activity" })).toHaveAttribute(
        "aria-selected",
        "true",
      )
      await expect(
        page.getByRole("textbox", { name: "Answer for greeting" }),
      ).toBeVisible()

      await page.keyboard.press("ControlOrMeta+k")
      await search.fill("test-workspace")
      await expect(decisions).toHaveCount(5)
      await expect(
        palette.getByRole("option", { name: "Stop test-workspace" }),
      ).toBeVisible()
      await search.fill("earlier")
      await search.press("Enter")
      await expect(page.locator('[data-task="earlier"]')).toBeInViewport()
      await expect(page.locator('[data-task="earlier"]')).toHaveAttribute(
        "aria-current",
        "true",
      )
      await page.keyboard.press("ControlOrMeta+k")
      await search.fill("failed setup test-workspace")
      await expect(decisions).toHaveAccessibleName(
        "View failed setup test-workspace",
      )
      await search.press("Enter")
      await expect(page).toHaveURL(
        /#\/workspaces\/test-workspace\?tab=logs&context=default&run=11111111-1111-4111-8111-111111111111&invocation=a1111111-0000-4000-8000-000000000001$/,
      )
      await expect(
        page.getByTestId("workspace-run-logs").getByText("npm install"),
      ).toBeVisible()

      await page.keyboard.press("ControlOrMeta+k")
      await search.fill("greeting-race")
      await expect(decisions).toHaveAccessibleName(
        "Review comparison greeting-race",
      )
      await search.press("Enter")
      await expect(page).toHaveURL(/#\/compare\/greeting-race$/)
      await expect(
        page.getByRole("heading", { name: "greeting-race" }),
      ).toBeVisible()
    } finally {
      await app.close()
    }
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
})
