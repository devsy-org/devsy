import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import {
  launchApp,
  openSettingsSection,
  resetMockState,
} from "./electron-app.js"

let app: ElectronApplication
let page: Page

test.beforeAll(async () => {
  resetMockState()
  ;({ app, page } = await launchApp())
})

test.afterAll(async () => {
  await app.close()
})

test.describe("Keyboard shortcuts", () => {
  test("opens the new workspace wizard every time", async () => {
    const wizard = page.getByRole("dialog", { name: "Create workspace" })

    for (let attempt = 0; attempt < 2; attempt++) {
      await page.keyboard.press("ControlOrMeta+n")
      await expect(wizard).toBeVisible()
      await expect(page).toHaveURL(/#\/workspaces$/)
      await page.keyboard.press("Escape")
      await expect(wizard).toBeHidden()
    }
  })

  test("does not open the wizard over another dialog", async () => {
    await openSettingsSection(page, "#/providers")
    await page
      .getByRole("button", { name: "Add provider", exact: true })
      .click()
    const providerWizard = page.getByRole("dialog", { name: "Add provider" })
    await expect(providerWizard).toBeVisible()
    await page.keyboard.press("ControlOrMeta+n")
    await expect(providerWizard).toBeVisible()
    await expect(page).toHaveURL(/#\/providers\/add$/)
    await page.keyboard.press("Escape")
  })

  test("closes the palette when a shortcut navigates", async () => {
    const palette = page.getByRole("dialog", { name: "Command Palette" })

    await page.keyboard.press("ControlOrMeta+k")
    await expect(palette).toBeVisible()
    await page.keyboard.press("ControlOrMeta+,")
    await expect(palette).toBeHidden()
    await expect(page).toHaveURL(/#\/settings$/)
  })

  test("creates a workspace from the palette", async () => {
    await page.keyboard.press("ControlOrMeta+k")
    await page.getByRole("option", { name: /New workspace/ }).click()
    await expect(
      page.getByRole("dialog", { name: "Create workspace" }),
    ).toBeVisible()
    await page.keyboard.press("Escape")
  })
})
