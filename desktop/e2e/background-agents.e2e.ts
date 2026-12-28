import { unlinkSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

const STATE = join(tmpdir(), "devsy-mock-agent.json")

function reset(): void {
  try {
    unlinkSync(STATE)
  } catch {}
}

test.describe("Background agents", () => {
  let app: ElectronApplication | undefined
  let page: Page

  test.beforeEach(async () => {
    resetMockState()
    reset()
    const launched = await launchApp()
    app = launched.app
    page = launched.page
  })

  test.afterEach(async () => {
    await app?.close()
    app = undefined
    reset()
  })

  test("starts a task, answers it, reviews and keeps the change", async () => {
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.locator('[data-slot="background-agents"]')
    await section.getByRole("button", { name: "New task" }).click()
    await section
      .getByLabel("Task", { exact: true })
      .fill("Friendlier greeting")
    await section.getByRole("button", { name: "Own command" }).click()
    await section.getByLabel("Agent command").fill("my-agent")
    await section.getByRole("button", { name: "Start task" }).click()

    await expect(
      section.getByText("Which greeting should it use?"),
    ).toBeVisible()
    await section.getByLabel(/Answer for/).fill("Hello")
    await section.getByRole("button", { name: "Send" }).click()

    await expect(section.getByText("Used Hello")).toBeVisible()
    await section.getByRole("button", { name: "Review changes" }).click()
    await expect(section.getByText("+Hello")).toBeVisible()
    await section.getByRole("button", { name: "Keep changes" }).click()
    await expect(section.getByText(/\+1 -1, kept/)).toBeVisible()
    await expect(
      section.getByRole("button", { name: "Keep changes" }),
    ).toHaveCount(0)
  })

  test("answers a question from the Inbox with one of its choices", async () => {
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.locator('[data-slot="background-agents"]')
    await section.getByRole("button", { name: "New task" }).click()
    await section
      .getByLabel("Task", { exact: true })
      .fill("Friendlier greeting")
    await section.getByRole("button", { name: "Own command" }).click()
    await section.getByLabel("Agent command").fill("my-agent")
    await section.getByRole("button", { name: "Start task" }).click()
    await expect(
      section.getByText("Which greeting should it use?"),
    ).toBeVisible()

    await page.evaluate(() => {
      location.hash = "/"
    })
    const item = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Which greeting should it use?" })
    await expect(item.getByRole("button", { name: "Howdy" })).toBeVisible()
    await page.screenshot({ path: "/tmp/inbox-question.png" })
    await item.getByRole("button", { name: "Howdy" }).click()
    await expect(item).toHaveCount(0)
  })

  test("drops a question from the Inbox without answering it", async () => {
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.locator('[data-slot="background-agents"]')
    await section.getByRole("button", { name: "New task" }).click()
    await section
      .getByLabel("Task", { exact: true })
      .fill("Friendlier greeting")
    await section.getByRole("button", { name: "Own command" }).click()
    await section.getByLabel("Agent command").fill("my-agent")
    await section.getByRole("button", { name: "Start task" }).click()
    await expect(
      section.getByRole("button", { name: "Dismiss question" }),
    ).toBeVisible()

    await page.evaluate(() => {
      location.hash = "/"
    })
    const item = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Which greeting should it use?" })
    await item.getByRole("button", { name: /Dismiss the question/ }).click()
    await expect(item).toHaveCount(0)
  })
})
