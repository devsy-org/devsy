import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("verifies evidence through the palette and clears changed inputs", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ dialog }) => {
      dialog.showOpenDialog = async () => ({
        canceled: false,
        filePaths: ["/example/repository"],
      })
    })
    await page.keyboard.press("Control+k")
    await page
      .getByPlaceholder("Search or run an action...")
      .fill("verify delivery evidence")
    await page
      .getByRole("option", { name: /Verify.*delivery evidence/ })
      .click()
    await page.getByRole("button", { name: "Choose repository" }).click()
    const goal = page.getByLabel("Goal ID")
    const verify = page.getByRole("button", { name: "Verify evidence" })
    await goal.fill("good")
    await verify.click()
    await expect(page.getByText("Evidence matches · Delivered")).toBeVisible()
    await goal.fill("unmet")
    await expect(page.getByText("Evidence matches · Delivered")).toHaveCount(0)
    await verify.click()
    await expect(
      page.getByText("Evidence matches · Delivery requirement not met"),
    ).toBeVisible()
    await goal.fill("mismatch")
    await verify.click()
    await expect(
      page.getByText("Evidence mismatch · Not verified"),
    ).toBeVisible()
    await goal.fill("malformed")
    await verify.click()
    await expect(page.getByRole("alert")).toContainText(
      "could not be completed",
    )
    await goal.fill("error")
    await verify.click()
    await expect(page.getByRole("alert")).toContainText(
      "could not be completed",
    )
    await goal.fill("good")
    await page
      .getByLabel("Required full commit (optional)")
      .fill("a".repeat(40))
    await verify.click()
    await expect(
      page.getByText("Evidence matches · Delivery requirement not met"),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})
