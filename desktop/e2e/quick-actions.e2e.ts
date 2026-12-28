import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

let app: ElectronApplication
let page: Page

test.beforeAll(async () => {
  resetMockState()
  ;({ app, page } = await launchApp())
  await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
})

test.afterAll(async () => {
  await app.close()
})

test.describe("Quick workspace actions", () => {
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
