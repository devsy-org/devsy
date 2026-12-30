import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("previews local startup without creating a workspace and clears changed input", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page
      .getByRole("button", { name: "Create workspace", exact: true })
      .click()
    const dialog = page.getByRole("dialog")
    await dialog.getByText("Local Directory", { exact: true }).click()
    const folder = dialog.getByLabel("Local Directory *")
    await folder.fill("/example/project")
    const preview = dialog.getByRole("region", { name: "Startup preview" })
    await preview.getByRole("button", { name: "Preview startup" }).click()
    await expect(preview).toContainText("initializeCommand")
    await expect(preview).toContainText("host")
    await expect(preview).toContainText("NET_ADMIN")
    await expect(preview).toContainText("8gb")
    await expect(
      preview.getByRole("region", { name: "Before connection" }),
    ).toContainText("initializeCommand")
    await expect(
      preview.getByRole("region", { name: "After connection" }),
    ).toContainText("postStartCommand")
    await expect(preview).toContainText("postCreateCommand")
    await expect(preview).toContainText("After connection")
    await expect(preview).toContainText("Source: image")
    await preview.scrollIntoViewIfNeeded()
    await page.screenshot({
      path: test.info().outputPath("startup-preview.png"),
    })
    const snapshot = await page.evaluate(async () =>
      window.electronAPI.invoke("workspace_snapshot"),
    )
    expect(JSON.stringify(snapshot)).not.toContain("/example/project")
    await folder.fill("/example/changed")
    await expect(preview).not.toContainText("initializeCommand")
    await dialog.getByRole("button", { name: "Show advanced options" }).click()
    await dialog.locator("#workspace-devcontainer-mode").click()
    await page.getByRole("option", { name: "Config file path" }).click()
    await dialog
      .getByLabel("Config file path", { exact: true })
      .fill(".devcontainer/custom.json")
    await preview.getByRole("button", { name: "Preview startup" }).click()
    await expect(preview).toContainText("Source: dockerfile")
    await dialog
      .getByLabel("Config file path", { exact: true })
      .fill(".devcontainer/other.json")
    await expect(preview).not.toContainText("Source: dockerfile")
    await expect(
      dialog.getByRole("button", { name: "Create", exact: true }),
    ).toBeEnabled()
  } finally {
    await app.close()
  }
})
