import { readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { expect, test } from "@playwright/test"
import {
  launchApp,
  resetAgentTaskCache,
  resetMockState,
} from "./electron-app.js"

const file = join(tmpdir(), "devsy-mock-agent.json")

test.beforeEach(() => {
  resetMockState()
  resetAgentTaskCache()
})

test.afterEach(() => {
  rmSync(file, { force: true })
})

test("reviews a task before keeping it", async () => {
  writeFileSync(
    file,
    JSON.stringify([
      {
        workspace: "test-workspace",
        name: "review",
        task: "Review the greeting",
        status: "done",
        turn: 1,
        started: "2026-01-01T00:00:00Z",
        files: 1,
        added: 1,
        removed: 1,
      },
    ]),
  )
  const { app, page } = await launchApp()
  try {
    await page.evaluate(() => {
      location.hash = "/workspaces/test-workspace"
    })
    const section = page.locator('[data-slot="background-agents"]')
    await expect(section.getByText("Review the greeting")).toBeVisible()
    const keep = section.getByRole("button", { name: "Keep changes" })
    await expect(keep).toBeDisabled()
    await section.getByRole("button", { name: "Review changes" }).click()
    await expect(section.getByText("+Hello")).toBeVisible()
    await expect(keep).toBeEnabled()
    await page.screenshot({ path: test.info().outputPath("review.png") })
    const tasks = JSON.parse(readFileSync(file, "utf8"))
    tasks[0].revision = 1
    writeFileSync(file, JSON.stringify(tasks))
    await keep.click()
    await expect(keep).toBeDisabled()
    expect(JSON.parse(readFileSync(file, "utf8"))[0].kept).toBeUndefined()
    await section.getByRole("button", { name: "Review changes" }).click()
    await expect(keep).toBeEnabled()
    await keep.click()
    await expect(section.getByText(/kept/)).toBeVisible()
  } finally {
    await app.close()
  }
})

test("Inbox keeps only after reviewing", async () => {
  writeFileSync(
    file,
    JSON.stringify([
      {
        workspace: "test-workspace",
        name: "review",
        task: "Review the greeting",
        status: "done",
        turn: 1,
        started: "2026-01-01T00:00:00Z",
        files: 1,
        added: 1,
        removed: 1,
      },
    ]),
  )
  const { app, page } = await launchApp()
  try {
    await page.evaluate(() => {
      location.hash = "/"
    })
    const row = page
      .locator('[data-slot="inbox-item"]')
      .filter({ hasText: "Review the greeting" })
    const keep = row.getByRole("button", { name: "Keep", exact: true })
    await expect(keep).toBeDisabled()
    await row.getByRole("button", { name: "Review changes" }).click()
    await expect(row.getByText("+Hello")).toBeVisible()
    await expect(keep).toBeEnabled()
    await keep.click()
    await expect
      .poll(() => JSON.parse(readFileSync(file, "utf8"))[0].kept)
      .toBe(true)
  } finally {
    await app.close()
  }
})

for (const failure of ["oldHelper", "large"] as const) {
  test(`blocks keeping when review is ${failure}`, async () => {
    writeFileSync(
      file,
      JSON.stringify([
        {
          workspace: "test-workspace",
          name: "review",
          task: "Review the greeting",
          status: "done",
          turn: 1,
          started: "2026-01-01T00:00:00Z",
          files: 1,
          added: 1,
          removed: 1,
          [failure]: true,
        },
      ]),
    )
    const { app, page } = await launchApp()
    try {
      await page.evaluate(() => {
        location.hash = "/workspaces/test-workspace"
      })
      const section = page.locator('[data-slot="background-agents"]')
      await section.getByRole("button", { name: "Review changes" }).click()
      await expect(
        page.getByText(
          failure === "large"
            ? "A complete review is unavailable. Update Devsy or review the changes outside Desktop."
            : /Review unsupported/,
        ),
      ).toBeVisible()
      await expect(
        section.getByRole("button", { name: "Review changes" }),
      ).toBeEnabled()
      await expect(
        section.getByRole("button", { name: "Keep changes" }),
      ).toBeDisabled()
      expect(JSON.parse(readFileSync(file, "utf8"))[0].kept).toBeUndefined()
    } finally {
      await app.close()
    }
  })
}
