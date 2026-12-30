import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("opens failed setup output while keeping workspace tools available", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    const row = page.locator("tbody tr").filter({ hasText: "test-workspace" })
    await expect(row.getByText("Running", { exact: true })).toBeVisible()
    await expect(row.getByText("Setup failed")).toBeVisible()
    await expect(
      row.getByRole("button", { name: "Open test-workspace in editor" }),
    ).toBeVisible()
    await expect(
      row.getByRole("button", { name: "Open terminal in test-workspace" }),
    ).toBeVisible()
    await row
      .getByRole("button", { name: "View setup output for test-workspace" })
      .press("Enter")
    const history = page.getByTestId("workspace-run-logs")
    await expect(history.getByText("npm install")).toBeVisible()
    await expect(history.getByLabel("Run")).toHaveValue(
      "11111111-1111-4111-8111-111111111111",
    )
    await expect(
      page.getByRole("button", { name: "Terminal", exact: true }),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})

test("filters the inventory by provider, status and search", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await expect(page.getByRole("button", { name: "1 Running" })).toBeVisible()
    await expect(page.getByRole("button", { name: "1 Stopped" })).toBeVisible()
    await page.getByLabel("Filter by provider").selectOption("kubernetes")
    await page.getByRole("button", { name: "1 Stopped" }).click()
    await expect(
      page.getByRole("button", { name: "dev-env", exact: true }),
    ).toBeVisible()
    await expect(
      page.getByRole("button", { name: "Start dev-env" }),
    ).toBeVisible()
    await expect(
      page.getByRole("button", { name: "Open terminal in dev-env" }),
    ).toHaveCount(0)
    await expect(
      page.getByRole("button", { name: "test-workspace" }),
    ).toHaveCount(0)
    await page
      .getByPlaceholder("Search by name, source, branch, provider, IDE")
      .fill("missing")
    await expect(
      page.getByText("No workspaces match your search."),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})
