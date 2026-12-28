import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, openSettingsSection } from "./electron-app.js"

let app: ElectronApplication
let page: Page

async function navigate(hash: string) {
  await page.evaluate((route) => {
    window.location.hash = route
  }, hash)
  await expect(
    page.getByRole("heading", { name: "Secrets and variables", exact: true }),
  ).toBeVisible()
}

test.beforeAll(async () => {
  ;({ app, page } = await launchApp())
})
test.afterAll(async () => {
  await app.close()
})

test("unified navigation uses URL tabs and replaces legacy routes", async () => {
  const sidebar = page.locator('[data-sidebar="sidebar"]')
  await openSettingsSection(page, "#/variables")
  await expect(
    page.getByRole("tab", { name: "Secrets", exact: true }),
  ).toHaveAttribute("aria-selected", "true")
  await expect(
    sidebar.locator('a[href="#/secrets"], a[href="#/env"]'),
  ).toHaveCount(0)
  await page
    .getByRole("tab", { name: "Environment variables", exact: true })
    .click()
  await expect(page).toHaveURL(/#\/variables\?tab=env$/)
  await navigate("/secrets")
  await expect(page).toHaveURL(/#\/variables\?tab=secrets$/)
  await navigate("/env")
  await expect(page).toHaveURL(/#\/variables\?tab=env$/)
})
