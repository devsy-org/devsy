import { readFileSync, unlinkSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication } from "@playwright/test"
import { expect, test } from "@playwright/test"
import {
  launchApp,
  resetAgentTaskCache,
  resetMockState,
} from "./electron-app.js"

const state = join(tmpdir(), "devsy-mock-agent.json")
const unreachable = join(tmpdir(), "devsy-mock-agent-unreachable.json")

test("Activity opens only the newest review and keeps history reachable at narrow widths", async () => {
  resetMockState()
  resetAgentTaskCache()
  const base = {
    workspace: "test-workspace",
    status: "done",
    turn: 1,
    files: 1,
    added: 1,
    removed: 1,
  }
  writeFileSync(
    state,
    JSON.stringify([
      {
        ...base,
        name: "review",
        task: "Update the greeting in the example",
        turn: 3,
        started: "2026-01-06T00:00:00Z",
      },
      ...[5, 4, 3].map((day) => ({
        ...base,
        name: `earlier-${day}`,
        task: `Earlier edit ${day}`,
        started: `2026-01-0${day}T00:00:00Z`,
      })),
      {
        ...base,
        name: "question",
        task: "Choose the default greeting",
        status: "waiting",
        question: "Which greeting should it use?",
        options: ["Good morning", "Howdy"],
        files: 0,
        added: 0,
        removed: 0,
        started: "2026-01-02T00:00:00Z",
      },
      {
        ...base,
        name: "linked",
        task: "Read the old greeting",
        started: "2026-01-01T00:00:00Z",
      },
    ]),
  )
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ BrowserWindow }) => {
      BrowserWindow.getAllWindows()[0].setContentSize(800, 720)
    })
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.getByRole("region", { name: "Background agents" })
    const current = section.getByRole("list", {
      name: "Current background task",
    })
    const history = section.getByRole("list", { name: "Task history" })
    const trigger = current.getByRole("button", { name: "Review changes" })
    const ask = current.getByRole("button", { name: "Ask for changes" })
    const theme = page.getByRole("button", { name: /^(Light|Dark|System)$/ })
    await expect(theme).toHaveText("Dark")
    await expect(current.getByText("1 file changed · +1 -1")).toBeVisible()
    await expect(current.getByRole("textbox")).toHaveCount(0)
    await expect(
      current.getByRole("button", { name: /Keep changes|Discard/ }),
    ).toHaveCount(0)
    await expect(
      history.getByText("Which greeting should it use?"),
    ).toBeVisible()
    await expect(history.getByRole("button", { name: "Howdy" })).toBeEnabled()
    await expect(history.getByText("Read the old greeting")).toHaveCount(0)
    await expect(
      history.getByRole("button", { name: "Review changes" }),
    ).toHaveCount(0)
    await section.evaluate((element) =>
      element.scrollIntoView({ block: "start" }),
    )
    await page.screenshot({
      path: test.info().outputPath("activity-current-dark.png"),
      animations: "disabled",
    })

    await ask.press("Enter")
    await expect(
      current.getByRole("textbox", { name: "Changes for review" }),
    ).toBeFocused()
    await current.getByRole("button", { name: "Cancel" }).press("Enter")
    await expect(ask).toBeFocused()
    await trigger.press("Enter")
    const review = current.getByRole("region", {
      name: "Review review · Turn 3",
    })
    await expect(review.getByRole("heading")).toBeFocused()
    await expect(review.getByText("+Hello")).toBeVisible()
    await expect(
      review.getByRole("button", { name: "Keep changes" }),
    ).toBeEnabled()
    await page.keyboard.press("Tab")
    const back = review.getByRole("button", { name: "Back to task" })
    await expect(back).toBeFocused()
    await current.evaluate((element) =>
      element.scrollIntoView({ block: "start" }),
    )
    await page.screenshot({
      path: test.info().outputPath("activity-review-dark.png"),
      animations: "disabled",
    })
    const discard = review.getByRole("button", { name: "Discard" })
    await discard.press("Enter")
    await expect(page.getByRole("dialog")).toBeVisible()
    await page.keyboard.press("Escape")
    await expect(discard).toBeFocused()
    await back.press("Enter")
    await expect(trigger).toBeFocused()
    await expect(review).toHaveCount(0)

    for (let attempt = 0; attempt < 3; attempt++) {
      if ((await theme.textContent())?.trim() === "Light") break
      await theme.click()
    }
    await expect(theme).toHaveText("Light")
    await trigger.press("Enter")
    await expect(review.getByRole("heading")).toBeFocused()
    await current.evaluate((element) =>
      element.scrollIntoView({ block: "start" }),
    )
    await page.screenshot({
      path: test.info().outputPath("activity-review-light.png"),
      animations: "disabled",
    })
    expect(await page.evaluate(() => window.innerWidth)).toBeLessThanOrEqual(
      800,
    )
    await back.press("Enter")
    await page.evaluate(() => {
      location.hash =
        "/workspaces/test-workspace?tab=activity&context=default&task=linked"
    })
    const linked = history
      .getByRole("listitem")
      .filter({ hasText: "Read the old greeting" })
    await expect(linked).toBeFocused()
    await expect(linked).toHaveAttribute("aria-current", "true")
    await expect(
      linked.getByRole("button", {
        name: /Review changes|Keep changes|Discard/,
      }),
    ).toHaveCount(0)
  } finally {
    await app.close()
    clear(state)
  }
})

function clear(path: string) {
  try {
    unlinkSync(path)
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error
  }
}

test("Activity blocks stale decisions and recovers after refresh", async () => {
  let app: ElectronApplication | undefined
  resetMockState()
  clear(state)
  clear(unreachable)
  writeFileSync(
    state,
    JSON.stringify([
      {
        workspace: "test-workspace",
        name: "review",
        task: "Review cached work",
        status: "done",
        turn: 1,
        started: "2026-01-01T00:00:00Z",
        files: 1,
        added: 1,
        removed: 0,
      },
    ]),
  )
  try {
    const launched = await launchApp()
    app = launched.app
    const page = launched.page
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.locator('[data-slot="background-agents"]')
    await expect(section.getByText("Review cached work")).toBeVisible()
    await expect(section.getByRole("button", { name: "Discard" })).toHaveCount(
      0,
    )
    await section.getByRole("button", { name: "Review changes" }).click()
    await expect(section.getByRole("button", { name: "Discard" })).toBeEnabled()
    await section.getByRole("button", { name: "Discard" }).click()
    await expect(page.getByRole("dialog")).toBeVisible()
    writeFileSync(unreachable, JSON.stringify(["test-workspace"]))
    await page.evaluate(() => window.electronAPI.invoke("agent_task_refresh"))
    await expect(section.getByText(/last known state/)).toBeVisible()
    await expect(page.getByRole("dialog")).toHaveCount(0)
    await expect(
      section.getByRole("button", { name: "Keep changes" }),
    ).toHaveCount(0)
    await expect(section.getByRole("button", { name: "Discard" })).toHaveCount(
      0,
    )
    await expect(
      section.getByRole("button", { name: "Review changes" }),
    ).toBeDisabled()
    await expect(
      section.getByRole("button", { name: "Ask for changes" }),
    ).toBeDisabled()
    await expect(section.getByRole("textbox")).toHaveCount(0)
    await page.screenshot({
      path: test.info().outputPath("activity-stale.png"),
    })
    expect(JSON.parse(readFileSync(state, "utf8"))[0].discarded).toBeUndefined()
    clear(unreachable)
    await section.getByRole("button", { name: "Refresh" }).click()
    await expect(section.getByText(/last known state/)).toHaveCount(0)
    await expect(
      section.getByRole("button", { name: "Keep changes" }),
    ).toHaveCount(0)
    await section.getByRole("button", { name: "Review changes" }).click()
    await expect(
      section.getByRole("button", { name: "Keep changes" }),
    ).toBeEnabled()
    await page.screenshot({
      path: test.info().outputPath("activity-recovered.png"),
    })
  } finally {
    await app?.close()
    clear(state)
    clear(unreachable)
  }
})
