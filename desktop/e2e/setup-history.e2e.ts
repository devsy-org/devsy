import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("finds retained output without a workspace or notification", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await page
      .locator('[data-sidebar="sidebar"] a[href="#/workspaces"]')
      .click()
    await page.getByRole("link", { name: "Setup history" }).click()
    const search = page.getByRole("searchbox", { name: "Search setup history" })
    await search.fill("DELETED")
    const runs = page.getByRole("list", { name: "Retained runs" })
    await expect(runs.getByRole("button")).toHaveCount(1)
    const row = runs.getByRole("button", { name: /deleted-project/ })
    await row.press("Enter")
    const logs = page.getByTestId("workspace-run-logs")
    await expect(
      logs.getByText(/Read-only history for deleted-project/),
    ).toBeVisible()
    await expect(logs.getByText("npm install")).toBeVisible()
    await expect(
      page.getByRole("button", { name: "Start", exact: true }),
    ).toHaveCount(0)
    const back = page.getByRole("button", { name: "Back to runs" })
    await expect(back).toBeFocused()
    await back.press("Enter")
    await expect(row).toBeFocused()
    await expect(search).toHaveValue("DELETED")
    await page.locator('main a[href="#/workspaces"]').click()
    await expect(
      page.getByRole("button", { name: "Create workspace" }),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})
