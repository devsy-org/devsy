import {
  type ElectronApplication,
  expect,
  type Page,
  test,
} from "@playwright/test"
import { launchApp } from "./electron-app.js"

let app: ElectronApplication
let page: Page

test.skip(process.platform !== "linux", "types into a POSIX shell")

test.beforeAll(async () => {
  ;({ app, page } = await launchApp())
  await page.click('[data-sidebar="sidebar"] a[href="#/terminals"]')
  await page.getByRole("button", { name: "New Shell", exact: true }).click()
  await page.locator(".xterm-screen").waitFor()
  await page.locator(".xterm-helper-textarea").focus()
  await page.keyboard.type("printf 'needle %s\\n' one two https://devsy.sh\n")
  await expect(page.locator(".xterm-rows")).toContainText("needle two")
})

test.afterAll(async () => {
  await app?.close()
})

test("finds text in the output", async () => {
  await page.keyboard.press("Control+Shift+F")
  const find = page.getByRole("textbox", { name: "Find in output" })
  await expect(find).toBeFocused()
  await find.fill("needle")
  await expect(page.getByRole("search")).toContainText(/\d+ of \d+/)
  await page.screenshot({ path: "test-results/terminal-find.png" })
  await find.press("Escape")
  await expect(find).toBeHidden()
  await expect(page.locator(".xterm-helper-textarea")).toBeFocused()
})

test("changes the text size without leaving the page", async () => {
  const row = page.locator(".xterm-rows > div").first()
  const before = (await row.boundingBox())?.height ?? 0
  await page.keyboard.press("Control+=")
  await page.keyboard.press("Control+=")
  await expect
    .poll(async () => (await row.boundingBox())?.height ?? 0)
    .toBeGreaterThan(before)
  await page.keyboard.press("Control+0")
  await expect
    .poll(async () => (await row.boundingBox())?.height ?? 0)
    .toBe(before)
  expect(page.url()).toContain("#/terminals")
})

test("copies and pastes from the right-click menu", async () => {
  await app.evaluate(({ clipboard }) => clipboard.writeText("echo pasted-ok\n"))
  await page.locator(".xterm-screen").click({ button: "right" })
  await page.screenshot({ path: "test-results/terminal-menu.png" })
  await page.getByRole("menuitem", { name: /^Paste/ }).click()
  await expect(page.locator(".xterm-rows")).toContainText("pasted-ok")

  await page.locator(".xterm-screen").click({ button: "right" })
  await page.getByRole("menuitem", { name: "Select All" }).click()
  await page.keyboard.press("Control+Shift+C")
  await expect
    .poll(() => app.evaluate(({ clipboard }) => clipboard.readText()))
    .toContain("needle two")
})

test("keeps the output when returning to the page", async () => {
  await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
  await page.click('[data-sidebar="sidebar"] a[href="#/terminals"]')
  await expect(page.locator(".xterm-rows")).toContainText("needle two")
  await expect(page.locator(".xterm")).toHaveCount(1)
})

test("opens web links outside the app", async () => {
  await app.evaluate(({ shell }) => {
    const opened: string[] = []
    Object.assign(globalThis, { opened })
    shell.openExternal = async (url) => {
      opened.push(url)
    }
  })
  const line = page
    .locator(".xterm-rows > div")
    .filter({ hasText: /^needle https:\/\/devsy\.sh/ })
    .first()
  const box = await line.boundingBox()
  if (!box) throw new Error("link line is not visible")
  const cell = box.height * 0.5
  await page.mouse.move(box.x + cell * 12, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.up()
  await expect
    .poll(() => app.evaluate(() => Reflect.get(globalThis, "opened")))
    .toEqual(["https://devsy.sh/"])
})

test("closes the terminal that exited, not the one in view", async () => {
  await page.getByRole("button", { name: "New shell", exact: true }).click()
  await expect(page.getByRole("tab")).toHaveCount(2)
  await expect(page.locator(".xterm-rows:visible")).toContainText(/[$#]/)
  await page.locator(".xterm-helper-textarea:visible").focus()
  await page.keyboard.type("sleep 1; exit\n")
  await page.getByRole("tab", { name: /Shell 1/ }).click()
  await expect(page.getByRole("tab")).toHaveCount(1)
  await expect(page.getByRole("tab", { name: /Shell 1/ })).toBeVisible()
})
