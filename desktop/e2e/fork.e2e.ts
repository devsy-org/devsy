import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("reviews a running workspace and forks it into a new checkout", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ dialog }) => {
      dialog.showOpenDialog = async () => ({
        canceled: false,
        filePaths: ["/tmp/fork-parent"],
      })
    })
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page
      .getByRole("button", { name: "test-workspace", exact: true })
      .click()
    await page.getByRole("button", { name: "Fork", exact: true }).click()
    const dialog = page.getByRole("dialog")
    await expect(
      dialog.getByRole("button", { name: "Fork workspace" }),
    ).toBeDisabled()
    await dialog.getByRole("button", { name: "Review HEAD" }).click()
    await expect(dialog.getByLabel("Reviewed commit")).toHaveText(
      "a".repeat(40),
    )
    await dialog.getByLabel("New workspace ID").fill("../escape")
    await dialog.getByLabel("Target provider").selectOption("docker")
    await dialog
      .getByRole("button", { name: "Choose parent directory" })
      .click()
    await expect(
      dialog.getByRole("button", { name: "Fork workspace" }),
    ).toBeDisabled()
    await dialog.getByLabel("New workspace ID").fill("workspace-copy")
    await dialog.getByRole("button", { name: "Fork workspace" }).click()
    await expect(
      dialog.getByText("Workspace workspace-copy was started."),
    ).toBeVisible()
    await dialog.getByRole("button", { name: "Open workspace" }).click()
    await expect(page).toHaveURL(/#\/workspaces\/workspace-copy$/)
  } finally {
    await app.close()
  }
})
