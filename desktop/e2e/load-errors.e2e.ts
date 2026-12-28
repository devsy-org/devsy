import { resolve } from "node:path"
import {
  type ElectronApplication,
  _electron as electron,
  expect,
  type Page,
  test,
} from "@playwright/test"

let app: ElectronApplication
let page: Page

test.beforeAll(async () => {
  app = await electron.launch({
    args: [resolve(import.meta.dirname, "../dist/main/index.js")],
    env: {
      ...process.env,
      NODE_ENV: "test",
      DEVSY_DISABLE_DAEMON: "true",
      DEVSY_CLI_PATH: resolve(import.meta.dirname, "fixtures/missing-devsy"),
    },
  })
  page = await app.firstWindow()
  await page.locator('[data-sidebar="sidebar"]').waitFor()
})

test.afterAll(async () => {
  await app.close()
})

for (const [route, title] of [
  ["/", "Could not load workspaces"],
  ["/machines", "Could not load machines"],
  ["/contexts", "Could not load contexts"],
]) {
  test(`explains a command line tool that cannot start on ${route}`, async () => {
    await page.evaluate((hash) => {
      location.hash = hash
    }, route)
    const alert = page.getByRole("alert").filter({ hasText: title })

    await expect(alert).toContainText("could not be started")
    await expect(alert.getByRole("button", { name: "Try again" })).toBeEnabled()
    await expect(alert.getByRole("button", { name: "Open logs" })).toBeVisible()
  })
}
