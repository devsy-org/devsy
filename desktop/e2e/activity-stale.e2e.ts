import { readFileSync, unlinkSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

const state = join(tmpdir(), "devsy-mock-agent.json")
const unreachable = join(tmpdir(), "devsy-mock-agent-unreachable.json")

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
    await expect(
      section.getByRole("button", { name: "Discard" }),
    ).toBeDisabled()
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
    ).toBeDisabled()
    await expect(
      section.getByRole("button", { name: "Discard" }),
    ).toBeDisabled()
    await expect(
      section.getByRole("button", { name: "Review changes" }),
    ).toBeDisabled()
    await expect(section.getByLabel("Follow-up for review")).toBeDisabled()
    await page.screenshot({
      path: test.info().outputPath("activity-stale.png"),
    })
    expect(JSON.parse(readFileSync(state, "utf8"))[0].discarded).toBeUndefined()
    clear(unreachable)
    await section.getByRole("button", { name: "Refresh" }).click()
    await expect(section.getByText(/last known state/)).toHaveCount(0)
    await expect(
      section.getByRole("button", { name: "Keep changes" }),
    ).toBeDisabled()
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
