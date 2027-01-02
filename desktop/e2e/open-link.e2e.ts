import { expect, test } from "@playwright/test"
import { launchApp } from "./electron-app.js"

const source = "https://github.com/devsy-org/examples"
const link = `devsy://open?source=${encodeURIComponent(source)}`

test("a link fills the new workspace form and creates nothing", async () => {
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ app }, url) => {
      app.emit("open-url", { preventDefault: () => {} }, url)
    }, link)
    await expect(page.getByLabel("Repository URL *")).toHaveValue(source)
    await expect(
      page.getByText("A link filled in this repository"),
    ).toBeVisible()
    await page.keyboard.press("Escape")
    await expect(page.getByLabel("Repository URL *")).toBeHidden()

    await app.evaluate(({ app }, url) => {
      app.emit("second-instance", {}, ["devsy", url])
    }, link)
    await expect(page.getByLabel("Repository URL *")).toHaveValue(source)
  } finally {
    await app.close()
  }
})
