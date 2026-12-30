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
    await search.fill("DELETED-PROJECT")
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
    await expect(search).toHaveValue("DELETED-PROJECT")
    await page.locator('main a[href="#/workspaces"]').click()
    await expect(
      page.getByRole("button", { name: "Create workspace" }),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})

test("filters incomplete output independently and keeps filters and focus", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await page
      .locator('[data-sidebar="sidebar"] a[href="#/workspaces"]')
      .click()
    await page.getByRole("link", { name: "Setup history" }).click()
    const search = page.getByRole("searchbox", { name: "Search setup history" })
    await search.fill("deleted")
    const runs = page.getByRole("list", { name: "Retained runs" })
    const incomplete = page.getByRole("button", { name: "Incomplete output" })
    const failed = page.getByRole("button", { name: "Failed commands" })
    await incomplete.click()
    await expect(runs.getByRole("button")).toHaveCount(3)
    await expect(
      runs.getByRole("button", { name: /deleted-recording/ }),
    ).toHaveCount(0)
    await failed.click()
    await expect(runs.getByRole("button")).toHaveCount(2)
    await expect(
      runs.getByRole("button", { name: /deleted-unavailable/ }),
    ).toBeVisible()
    await page.screenshot({
      path: test.info().outputPath("incomplete-output.png"),
    })
    const row = runs.getByRole("button", { name: /deleted-project/ })
    await row.press("Enter")
    const back = page.getByRole("button", { name: "Back to runs" })
    await expect(back).toBeFocused()
    await back.press("Enter")
    await expect(row).toBeFocused()
    await expect(search).toHaveValue("deleted")
    await expect(incomplete).toHaveAttribute("aria-pressed", "true")
    await expect(failed).toHaveAttribute("aria-pressed", "true")
    await expect(runs.getByRole("button")).toHaveCount(2)
  } finally {
    await app.close()
  }
})
