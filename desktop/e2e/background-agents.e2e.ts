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
const SETUP_STARTS = join(tmpdir(), "devsy-mock-setup-starts.jsonl")
const SETUP_PASSED = "66666666-6666-4666-8666-666666666666"
const SETUP_DEFERRED_FAILURE = "77777777-7777-4777-8777-777777777777"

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
  try {
    unlinkSync(SETUP_STARTS)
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

  test("checks the exact retained setup run and keeps a refused draft", async () => {
    writeFileSync(SETUP_STARTS, "")
    await start()
    await app?.evaluate(({ BrowserWindow }) =>
      BrowserWindow.getAllWindows()[0].setContentSize(800, 720),
    )
    await page.getByRole("link", { name: "Workspaces", exact: true }).click()
    await page
      .getByRole("button", { name: "test-workspace", exact: true })
      .click()
    await page.getByRole("tab", { name: "Activity" }).click()
    await page.getByRole("button", { name: "New task" }).press("Enter")
    const form = page.getByRole("form", { name: "New background task" })
    const task = form.getByLabel("Task", { exact: true })
    const command = form.getByLabel("Agent command")
    const requireSetup = form.getByRole("checkbox", {
      name: "Require a successful setup run",
    })
    const submit = form.getByRole("button", { name: "Start task" })
    await expect(requireSetup).not.toBeChecked()
    await task.fill("Check the greeting")
    await form.getByRole("button", { name: "Own command" }).press("Enter")
    await command.fill("my-agent")
    await requireSetup.press("Space")
    await expect(submit).toBeDisabled()

    const picker = form.getByRole("combobox", { name: "Retained setup run" })
    await expect(picker.locator("option")).toHaveCount(4)
    await expect(picker).toHaveValue("")
    await page.keyboard.press("Tab")
    await expect(picker).toBeFocused()
    await picker.selectOption(SETUP_DEFERRED_FAILURE)
    const record = form.locator("dl")
    await expect(record).toContainText(SETUP_DEFERRED_FAILURE)
    await expect(form.getByText("succeeded", { exact: true })).toBeVisible()
    await expect(form.getByText("partial", { exact: true })).toBeVisible()
    await submit.press("Enter")
    await expect(form.getByRole("alert")).toContainText(
      "Required setup run did not pass: a setup hook failed",
    )
    await expect(task).toHaveValue("Check the greeting")
    await expect(command).toHaveValue("my-agent")
    await expect(requireSetup).toBeChecked()
    await expect(picker).toHaveValue(SETUP_DEFERRED_FAILURE)
    await expect(page.getByText("Which greeting should it use?")).toHaveCount(0)
    await expect(form).toBeVisible()
    expect(await page.evaluate(() => window.innerWidth)).toBeLessThanOrEqual(
      810,
    )
    await submit.scrollIntoViewIfNeeded()
    await page.screenshot({
      path: test.info().outputPath("setup-guard-refused-narrow.png"),
      animations: "disabled",
    })

    await picker.selectOption(SETUP_PASSED)
    await expect(record).toContainText(SETUP_PASSED)
    await requireSetup.scrollIntoViewIfNeeded()
    await page.screenshot({
      path: test.info().outputPath("setup-guard-selection-narrow.png"),
      animations: "disabled",
    })
    await submit.press("Enter")
    await expect(form).toHaveCount(0)
    await expect(page.getByText("Which greeting should it use?")).toBeVisible()
    expect(
      readFileSync(SETUP_STARTS, "utf8")
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line)),
    ).toEqual([
      {
        workspace: "test-workspace",
        context: "default",
        runId: SETUP_DEFERRED_FAILURE,
      },
      { workspace: "test-workspace", context: "default", runId: SETUP_PASSED },
    ])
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
