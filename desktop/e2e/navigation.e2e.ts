import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, openSettingsSection } from "./electron-app.js"

let app: ElectronApplication
let page: Page

test.beforeAll(async () => {
  ;({ app, page } = await launchApp())
})

test.afterAll(async () => {
  await app.close()
})

test.describe("Sidebar Navigation", () => {
  test("opens review destinations from the rail and launcher", async () => {
    const sidebar = page.locator('[data-sidebar="sidebar"]')
    for (const destination of [
      { name: "Compare", route: "compare" },
      { name: "Verify", route: "evidence" },
    ]) {
      const link = sidebar.getByRole("link", {
        name: destination.name,
        exact: true,
      })
      await link.click()
      await expect(page).toHaveURL(new RegExp(`#/${destination.route}$`))
      await expect(link).toHaveAttribute("aria-current", "page")
      await sidebar.locator('a[href="#/"]').click()
      await expect(page).toHaveURL(/#\/$/)
      await sidebar.getByRole("button", { name: /Actions/ }).click()
      const palette = page.getByRole("dialog", { name: "Command Palette" })
      await palette
        .getByRole("option", { name: new RegExp(`^${destination.name}\\b`) })
        .click()
      await expect(page).toHaveURL(new RegExp(`#/${destination.route}$`))
      await expect(link).toHaveAttribute("aria-current", "page")
    }
  })

  test("retains navigation when the sidebar is collapsed", async () => {
    await page.keyboard.press("ControlOrMeta+b")
    const link = page.locator('[data-sidebar="sidebar"] a[href="#/compare"]')
    await link.click()
    await expect(page).toHaveURL(/#\/compare$/)
    await expect(link).toHaveAttribute("aria-current", "page")
    await page.locator('[data-sidebar="sidebar"] a[href="#/evidence"]').click()
    await expect(page).toHaveURL(/#\/evidence$/)
    await page.keyboard.press("ControlOrMeta+b")
  })

  test("keeps review navigation usable in light mode at a narrow width", async () => {
    await app.evaluate(({ BrowserWindow }) => {
      BrowserWindow.getAllWindows()[0].setContentSize(800, 700)
    })
    const theme = page.getByRole("button", { name: /^(Light|Dark|System)$/ })
    for (let attempt = 0; attempt < 3; attempt++) {
      if ((await theme.textContent())?.trim() === "Light") break
      await theme.click()
    }
    await expect(theme).toHaveText("Light")
    await page.keyboard.press("ControlOrMeta+k")
    await page.getByPlaceholder("Search or run an action...").fill("Verify")
    await page.getByRole("option", { name: /^Verify/ }).click()
    await expect(page).toHaveURL(/#\/evidence$/)
    await app.evaluate(({ BrowserWindow }) => {
      BrowserWindow.getAllWindows()[0].setContentSize(1280, 820)
    })
  })

  test("should navigate to Workspaces page", async () => {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/workspaces/i, { timeout: 5000 })
  })

  test("should navigate to Providers page", async () => {
    await openSettingsSection(page, "#/providers")
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/providers/i, { timeout: 5000 })
  })

  test("should navigate to Machines page", async () => {
    await openSettingsSection(page, "#/machines")
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/machines/i, { timeout: 5000 })
  })

  test("should navigate to Contexts page", async () => {
    await openSettingsSection(page, "#/contexts")
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/contexts/i, { timeout: 5000 })
  })

  test("should navigate to Terminals page", async () => {
    await page.click('[data-sidebar="sidebar"] a[href="#/terminals"]')
    // Terminals page doesn't have an h1 - it shows "No active terminals" or the terminal tabs
    const main = page.locator('[data-slot="sidebar-inset"]')
    await expect(main).toContainText(/no active terminals|new shell/i, {
      timeout: 5000,
    })
  })

  test("should navigate to SSH Keys page", async () => {
    await openSettingsSection(page, "#/ssh-keys")
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/ssh keys/i, { timeout: 5000 })
  })

  test("should navigate to Settings page", async () => {
    await page.click('[data-sidebar="sidebar"] a[href="#/settings"]')
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/general/i, { timeout: 5000 })
  })

  test("should navigate back to the Inbox", async () => {
    await page.click('[data-sidebar="sidebar"] a[href="#/"]')
    const heading = page.locator('[data-slot="sidebar-inset"] h1').first()
    await expect(heading).toContainText(/inbox/i, { timeout: 5000 })
  })
})
