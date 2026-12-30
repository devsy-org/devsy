import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp } from "./electron-app.js"

function task(workspace: string, name: string, fields: object) {
  return {
    workspace,
    name,
    agent: "custom",
    task: `${name} task`,
    turn: 1,
    started: "2026-01-01T00:00:00Z",
    files: 0,
    added: 0,
    removed: 0,
    ...fields,
  }
}

const question = task("test-workspace", "greeting", {
  status: "waiting",
  question: "Which greeting should it use?",
  options: ["Good morning", "Howdy"],
})
const review = task("test-workspace", "docs", {
  status: "done",
  started: "2026-01-02T00:00:00Z",
  files: 1,
  added: 1,
  removed: 1,
})
const failure = task("dev-env", "upgrade", {
  status: "failed",
  error: "The tests did not pass",
})

test.describe("Inbox filters", () => {
  let app: ElectronApplication | undefined
  let page: Page
  let directory: string

  test.beforeEach(async () => {
    directory = mkdtempSync(join(tmpdir(), "inbox-"))
    writeFileSync(
      join(directory, "devsy-mock-agent.json"),
      JSON.stringify([question, review, failure]),
    )
    const tempKey = process.platform === "win32" ? "TEMP" : "TMPDIR"
    const previous = process.env[tempKey]
    process.env[tempKey] = directory
    try {
      const launched = await launchApp()
      app = launched.app
      page = launched.page
    } finally {
      if (previous === undefined) delete process.env[tempKey]
      else process.env[tempKey] = previous
    }
  })

  test.afterEach(async () => {
    try {
      await app?.close()
    } finally {
      app = undefined
      rmSync(directory, { recursive: true, force: true })
    }
  })

  test("searches and filters live items from the keyboard", async () => {
    const items = page.locator('[data-slot="inbox-item"]:visible')
    const search = page.getByRole("searchbox", { name: "Search the Inbox" })
    const groups = page.getByRole("group", { name: "Filter by group" })
    await expect(items).toHaveCount(4)

    await search.focus()
    await page.keyboard.type("greeting")
    await expect(items).toHaveCount(1)
    await expect(items.getByRole("button", { name: "Howdy" })).toBeVisible()

    await page.keyboard.press("Escape")
    await expect(items).toHaveCount(4)

    await page.keyboard.press("Tab")
    await expect(
      page.getByRole("combobox", { name: "Filter by provider" }),
    ).toBeFocused()
    const all = groups.getByRole("button", { name: /^All / })
    await expect(all).toHaveAccessibleName("All 4")
    const ready = groups.getByRole("button", { name: "Ready to review 1" })
    await all.focus()
    await page.keyboard.press("Tab")
    await page.keyboard.press("Tab")
    await expect(ready).toBeFocused()
    await page.keyboard.press("Space")
    await expect(
      groups.getByRole("button", { name: "Ready to review 1" }),
    ).toHaveAttribute("aria-pressed", "true")
    await expect(items).toHaveCount(1)
    await expect(
      items.getByRole("button", { name: "Review changes" }),
    ).toBeVisible()

    await groups.getByRole("button", { name: /^Waiting on you/ }).click()
    await expect(items).toHaveCount(3)
    await items.getByRole("button", { name: "Howdy" }).click()
    await expect(items).toHaveCount(2)
    await expect(
      groups.getByRole("button", { name: "Waiting on you 2" }),
    ).toHaveAttribute("aria-pressed", "true")
    await expect(
      groups.getByRole("button", { name: "Ready to review 1" }),
    ).toBeVisible()

    const provider = page.getByRole("combobox", { name: "Filter by provider" })
    await provider.selectOption("provider:kubernetes")
    await expect(items).toHaveCount(1)
    await expect(items.getByText("The tests did not pass")).toBeVisible()
    await provider.selectOption("all")
    await page.setViewportSize({ width: 700, height: 800 })
    await expect(provider).toBeVisible()
    await expect(
      groups.getByRole("button", { name: /^Waiting on you/ }),
    ).toBeVisible()
    await groups.getByRole("button", { name: /^Working/ }).click()
    await expect(page.getByText("No matching items")).toBeVisible()

    await search.fill("no such thing")
    await page.getByRole("button", { name: "Clear filters" }).press("Enter")
    await expect(search).toBeFocused()
    await expect(search).toHaveValue("")
    await expect(all).toHaveAttribute("aria-pressed", "true")
  })

  test("focuses the latest review below a long queue and returns focus to its row", async () => {
    const questions = Array.from({ length: 10 }, (_, index) => ({
      ...question,
      name: `question-${index}`,
      question: `Question ${index}`,
    }))
    const older = {
      ...review,
      name: "old-edit",
      started: "2025-12-31T00:00:00Z",
    }
    writeFileSync(
      join(directory, "devsy-mock-agent.json"),
      JSON.stringify([question, ...questions, older, review, failure]),
    )
    await page.setViewportSize({ width: 700, height: 650 })
    await page.evaluate(() => window.electronAPI.invoke("agent_task_refresh"))

    await expect(page.getByText("Question 9", { exact: true })).toBeVisible()
    await expect(page.getByText("Which greeting should it use?")).toBeVisible()
    const trigger = page.getByRole("button", { name: "Review changes" })
    await expect(trigger).toHaveCount(1)
    await expect(trigger).not.toBeInViewport()
    await expect(
      page.getByRole("button", { name: "Keep", exact: true }),
    ).toHaveCount(0)
    await trigger.focus()
    await page.keyboard.press("Enter")

    const panel = page.getByRole("region", { name: "Review docs" })
    await expect(panel.getByRole("heading")).toBeFocused()
    await expect(panel.getByText("test-workspace · Turn 1")).toBeVisible()
    await expect(panel.getByText("+Hello")).toBeInViewport({ ratio: 1 })
    await expect(panel.getByRole("button", { name: "Keep" })).toBeInViewport({
      ratio: 1,
    })
    await expect(panel.getByRole("button", { name: "Discard" })).toBeInViewport(
      { ratio: 1 },
    )

    await page.keyboard.press("Tab")
    await expect(
      panel.getByRole("button", { name: "Back to queue" }),
    ).toBeFocused()
    await page.keyboard.press("Enter")
    await expect(panel).toHaveCount(0)
    await expect(trigger).toBeFocused()
    await page
      .getByRole("searchbox", { name: "Search the Inbox" })
      .fill("Which greeting should it use?")
    await expect(page.getByRole("button", { name: "Howdy" })).toBeVisible()
  })

  test("shows why a truncated review cannot be decided and rejects an outdated snapshot", async () => {
    const statePath = join(directory, "devsy-mock-agent.json")
    writeFileSync(statePath, JSON.stringify([{ ...review, large: true }]))
    await page.evaluate(() => window.electronAPI.invoke("agent_task_refresh"))
    await page.getByRole("button", { name: "Review changes" }).click()

    const panel = page.getByRole("region", { name: "Review docs" })
    await expect(panel.getByRole("alert")).toContainText(
      "A complete review is unavailable",
    )
    await expect(panel.getByRole("region", { name: "Change" })).toHaveCount(0)
    await expect(
      panel.getByRole("button", { name: /^(Keep|Discard)$/ }),
    ).toHaveCount(0)

    writeFileSync(statePath, JSON.stringify([review]))
    await panel.getByRole("button", { name: "Review again" }).click()
    await expect(panel.getByText("+Hello")).toBeVisible()
    writeFileSync(statePath, JSON.stringify([{ ...review, revision: 1 }]))
    await panel.getByRole("button", { name: "Keep" }).click()
    await expect(
      panel.getByRole("button", { name: /^(Keep|Discard)$/ }),
    ).toHaveCount(0)
    await expect(
      panel.getByRole("button", { name: "Review again" }),
    ).toBeEnabled()
    expect(JSON.parse(readFileSync(statePath, "utf8"))[0].kept).toBeUndefined()
  })
})
