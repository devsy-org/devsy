import { execFileSync } from "node:child_process"
import { readFileSync, unlinkSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import {
  launchApp,
  resetAgentTaskCache,
  resetMockState,
} from "./electron-app.js"

const STATE = join(tmpdir(), "devsy-mock-agent.json")
const UNREACHABLE = join(tmpdir(), "devsy-mock-agent-unreachable.json")
const FAILED = join(tmpdir(), "devsy-mock-agent-failed")

function reset(): void {
  try {
    unlinkSync(STATE)
  } catch {}
  try {
    unlinkSync(UNREACHABLE)
  } catch {}
  try {
    unlinkSync(FAILED)
  } catch {}
}

test.describe("Background agents", () => {
  let app: ElectronApplication | undefined
  let page: Page

  test.beforeEach(() => {
    resetMockState()
    reset()
  })

  async function start() {
    const launched = await launchApp()
    app = launched.app
    page = launched.page
  }

  test.afterEach(async () => {
    await app?.close()
    app = undefined
    reset()
  })

  test("keeps unreachable tasks safe until refresh recovers them", async () => {
    const testInfo = test.info()
    execFileSync(process.execPath, [
      join(import.meta.dirname, "fixtures", "mock-devsy.cjs"),
      "workspace",
      "up",
      "dev-env",
    ])
    const task = {
      name: "review",
      task: "Review cached work",
      status: "done",
      turn: 1,
      started: "2026-01-01T00:00:00Z",
      files: 1,
      added: 1,
      removed: 0,
    }
    writeFileSync(
      STATE,
      JSON.stringify([
        { ...task, workspace: "test-workspace" },
        {
          ...task,
          workspace: "dev-env",
          name: "healthy",
          task: "Healthy work",
        },
      ]),
    )
    await start()
    let row = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Review cached work" })
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await app?.close()
    app = undefined
    writeFileSync(FAILED, "")
    await start()
    row = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Review cached work" })
    const healthy = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Healthy work" })
    await expect(page.getByText("Could not refresh agent tasks")).toBeVisible()
    await expect(row.getByText("Last known state")).toBeVisible()
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await page.screenshot({
      path: testInfo.outputPath("inbox-cached-failed.png"),
    })
    unlinkSync(FAILED)
    await page.getByRole("button", { name: "Retry" }).click()
    await expect(page.getByText("Could not refresh agent tasks")).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await page.screenshot({
      path: testInfo.outputPath("inbox-cached-recovered.png"),
    })
    await row.getByRole("button", { name: "Review changes" }).click()
    await expect(row.getByRole("button", { name: "Discard" })).toBeEnabled()
    await row.getByRole("button", { name: "Discard" }).click()
    await expect(
      page.getByRole("button", { name: "Discard changes" }),
    ).toBeVisible()
    writeFileSync(UNREACHABLE, JSON.stringify(["test-workspace"]))
    await page.evaluate(() => window.electronAPI.invoke("agent_task_refresh"))
    await expect(row.getByText("Last known state")).toBeVisible()
    await expect(
      page.getByRole("button", { name: "Discard changes" }),
    ).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Discard" })).toHaveCount(0)
    await expect(
      row.getByRole("button", { name: "Review changes" }),
    ).toBeDisabled()
    await expect(
      healthy.getByRole("button", { name: "Review changes" }),
    ).toBeEnabled()
    await expect(healthy.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await page.screenshot({ path: testInfo.outputPath("inbox-stale.png") })
    await row.getByRole("button", { name: "Refresh" }).click()
    await expect(row.getByRole("button", { name: "Refresh" })).toBeEnabled()
    await expect(row.getByText("Last known state")).toBeVisible()
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    expect(JSON.parse(readFileSync(STATE, "utf8"))[0].discarded).toBeUndefined()
    unlinkSync(UNREACHABLE)
    await row.getByRole("button", { name: "Refresh" }).click()
    await expect(row.getByText("Last known state")).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    await page.screenshot({ path: testInfo.outputPath("inbox-recovered.png") })
    await row.getByRole("button", { name: "Review changes" }).click()
    await expect(row.getByRole("button", { name: "Discard" })).toBeEnabled()
    await row.getByRole("button", { name: "Discard" }).click()
    writeFileSync(FAILED, "")
    await page.evaluate(() => window.electronAPI.invoke("agent_task_refresh"))
    await expect(page.getByText("Could not refresh agent tasks")).toBeVisible()
    await expect(row.getByText("Last known state")).toBeVisible()
    await expect(
      page.getByRole("button", { name: "Discard changes" }),
    ).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
    expect(JSON.parse(readFileSync(STATE, "utf8"))[0].discarded).toBeUndefined()
    unlinkSync(FAILED)
    await page.getByRole("button", { name: "Retry" }).click()
    await expect(page.getByText("Could not refresh agent tasks")).toHaveCount(0)
    await expect(row.getByRole("button", { name: "Keep" })).toHaveCount(0)
  })

  test("warns when the whole refresh fails and clears on an empty retry", async () => {
    resetAgentTaskCache()
    writeFileSync(FAILED, "")
    await start()
    await expect(page.getByText("Could not refresh agent tasks")).toBeVisible()
    await expect(page.getByText("Nothing needs you")).toHaveCount(0)
    await page.screenshot({
      path: test.info().outputPath("inbox-refresh-failed.png"),
    })
    unlinkSync(FAILED)
    await page.getByRole("button", { name: "Retry" }).click()
    await expect(page.getByText("Could not refresh agent tasks")).toHaveCount(0)
    const list = await page.evaluate(() =>
      window.electronAPI.invoke("agent_task_list"),
    )
    expect(list).toMatchObject({ tasks: [], refreshFailed: false })
    await page.screenshot({
      path: test.info().outputPath("inbox-refresh-recovered.png"),
    })
  })

  test("starts a task, answers it, reviews and keeps the change", async () => {
    await start()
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
    await start()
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
    await page.screenshot({
      path: test.info().outputPath("inbox-question.png"),
    })
    await item.getByRole("button", { name: "Howdy" }).click()
    await expect(item).toHaveCount(0)
  })

  test("drops a question from the Inbox without answering it", async () => {
    await start()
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
