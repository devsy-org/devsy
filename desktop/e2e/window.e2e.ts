import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp } from "./electron-app.js"

let app: ElectronApplication
let page: Page

async function resize(width: number, height: number): Promise<void> {
  await app.evaluate(
    ({ BrowserWindow }, size) => {
      BrowserWindow.getAllWindows()[0].setSize(size.width, size.height)
    },
    { width, height },
  )
}

function windowSize(): Promise<number[]> {
  return app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0].getSize(),
  )
}

test.beforeAll(async () => {
  ;({ app, page } = await launchApp())
})

test.afterAll(async () => {
  await resize(1200, 800)
  await app.close()
})

test("reopens at the size it was closed at", async () => {
  await resize(800, 600)
  await expect.poll(windowSize).toEqual([800, 600])
  await app.close()
  ;({ app, page } = await launchApp())
  expect(await windowSize()).toEqual([800, 600])
})

test("stays usable at the minimum size", async () => {
  await resize(640, 480)
  await expect.poll(() => page.evaluate(() => innerWidth)).toBeLessThan(768)

  await page.click('[data-sidebar="trigger"]')
  await page.click('[data-sidebar="sidebar"] a[href="#/settings"]')
  await expect(page.locator('[data-mobile="true"]')).toHaveCount(0)
  await expect(page.locator('nav[aria-label="Settings"]')).toBeVisible()

  const overflow = await page.evaluate(() => [
    document.documentElement.scrollWidth - innerWidth,
    document.documentElement.scrollHeight - innerHeight,
  ])
  expect(overflow).toEqual([0, 0])
})
