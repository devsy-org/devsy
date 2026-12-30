import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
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
    await page.keyboard.press("Tab")
    await expect(groups.getByRole("button", { name: "All" })).toBeFocused()
    await page.keyboard.press("Tab")
    await page.keyboard.press("Tab")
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
    await expect(groups.getByRole("button", { name: "All" })).toHaveAttribute(
      "aria-pressed",
      "true",
    )
  })
})
