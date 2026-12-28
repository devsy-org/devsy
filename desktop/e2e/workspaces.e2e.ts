import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

let app: ElectronApplication
let page: Page

interface CapturedWorkspaceStatus {
  phase?: string
  state?: string
  commandId?: string
  workspaceId?: string
}

test.beforeAll(async () => {
  resetMockState()
  ;({ app, page } = await launchApp())
  // Navigate to workspaces and wait for data to load from mock CLI
  await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
  await page
    .locator('[data-slot="sidebar-inset"] h1')
    .first()
    .waitFor({ timeout: 5000 })
  // Wait for the mock CLI data to populate via the watcher
  await page.locator("table").waitFor({ timeout: 10000 })
})

test.afterAll(async () => {
  await app.close()
})

test.describe("Workspaces Page", () => {
  test("should open the list without renderer errors", async () => {
    const errors: string[] = []
    const record = (error: Error) => errors.push(error.message)
    page.on("pageerror", record)
    await page.click('[data-sidebar="sidebar"] a[href="#/"]')
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page.locator("table").waitFor({ timeout: 10000 })
    await page.waitForTimeout(500)
    page.off("pageerror", record)
    expect(errors).toEqual([])
  })

  test("should list workspaces from CLI with correct names", async () => {
    const table = page.locator("table")
    await expect(table).toBeVisible()
    // Mock CLI returns "test-workspace" and "dev-env"
    await expect(table).toContainText("test-workspace")
    await expect(table).toContainText("dev-env")
  })

  test("should show provider names for each workspace", async () => {
    const table = page.locator("table")
    await expect(table).toContainText("docker")
    await expect(table).toContainText("kubernetes")
  })

  test("should show workspace status badges", async () => {
    const table = page.locator("table")
    await expect(table).toContainText("Running")
    await expect(table).toContainText("Stopped")
  })

  test("should open a workspace from the list with the keyboard", async () => {
    const name = page
      .locator("table")
      .getByRole("button", { name: "test-workspace", exact: true })
    await name.focus()
    await page.keyboard.press("Enter")
    await expect(page).toHaveURL(/#\/workspaces\/test-workspace$/)
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page.locator("table").waitFor({ timeout: 10000 })
  })
})

test.describe("Workspace lifecycle badges", () => {
  const api = async (channel: string, args: Record<string, unknown>) =>
    page.evaluate(
      ([c, a]) =>
        (
          window as unknown as {
            electronAPI: {
              invoke: (
                c: string,
                a?: Record<string, unknown>,
              ) => Promise<unknown>
            }
          }
        ).electronAPI.invoke(c as string, a as Record<string, unknown>),
      [channel, args] as const,
    )

  const workspaceSnapshot = async () =>
    (await api("workspace_snapshot", {})) as {
      workspaces: Array<{ id: string }>
      jobs: Record<string, { state: string }>
    }

  const waitForDeleteToSettle = async () => {
    await expect
      .poll(
        async () => {
          const snapshot = await workspaceSnapshot()
          return snapshot.jobs.deleteprobe?.state ?? "missing"
        },
        { timeout: 10000 },
      )
      .toMatch(/^(succeeded|failed|missing)$/)
  }

  test("shows a Deleting badge while removal is in flight, then removes the row", async () => {
    const main = page.locator('[data-slot="sidebar-inset"] main')
    let deleteAccepted = false
    let testError: unknown

    try {
      await api("workspace_up", {
        source: "https://example.com/deleteprobe.git",
        workspaceId: "deleteprobe",
      })
      await expect(
        main.getByRole("button", { name: "deleteprobe", exact: true }),
      ).toBeVisible({
        timeout: 5000,
      })

      // IPC acceptance is immediate; keep these assertions ahead of CLI completion.
      await api("workspace_delete", { workspaceId: "deleteprobe" })
      deleteAccepted = true

      await expect(main).toContainText("Deleting", { timeout: 3000 })
      await expect(
        main.getByRole("button", { name: "deleteprobe", exact: true }),
      ).not.toBeVisible({
        timeout: 10000,
      })
      await waitForDeleteToSettle()
    } catch (error) {
      testError = error
    }
    // Let an accepted delete finish before retrying cleanup.
    try {
      if (deleteAccepted) await waitForDeleteToSettle()
      const snapshot = await workspaceSnapshot()
      if (snapshot.workspaces.some(({ id }) => id === "deleteprobe")) {
        await api("workspace_delete", { workspaceId: "deleteprobe" })
        await waitForDeleteToSettle()
        // Avoid leaking this fixture into later tests.
        const finalSnapshot = await workspaceSnapshot()
        if (finalSnapshot.workspaces.some(({ id }) => id === "deleteprobe")) {
          throw new Error(
            "deleteprobe workspace still present after delete retry",
          )
        }
      }
    } catch (cleanupError) {
      if (testError) {
        throw new AggregateError(
          [testError, cleanupError],
          "Test and cleanup failed",
        )
      }
      throw cleanupError
    }
    if (testError) throw testError
  })
})

test.describe("Workspace detail flow", () => {
  test.beforeEach(async () => {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page.locator("table").waitFor({ timeout: 10000 })
  })

  const api = async (channel: string, args: Record<string, unknown>) =>
    page.evaluate(
      ([c, a]) =>
        (
          window as unknown as {
            electronAPI: {
              invoke: (
                c: string,
                a?: Record<string, unknown>,
              ) => Promise<unknown>
            }
          }
        ).electronAPI.invoke(c as string, a as Record<string, unknown>),
      [channel, args] as const,
    )

  test("groups project and editor settings while keeping technical details available", async () => {
    await page
      .locator("tbody tr")
      .filter({ hasText: "test-workspace" })
      .first()
      .click()
    const main = page.locator('[data-slot="sidebar-inset"] main')
    await main.getByRole("tab", { name: "Details", exact: true }).click()
    await expect(
      main.getByRole("heading", { name: "Project", exact: true }),
    ).toBeVisible()
    await expect(
      main.getByRole("heading", { name: "Editor and folder" }),
    ).toBeVisible()
    await expect(
      main.getByRole("region", { name: "Project", exact: true }),
    ).toContainText("https://github.com/example/repo")
    await expect(
      main.getByRole("button", { name: "Workspace IDE", exact: true }),
    ).toBeVisible()
    await expect(
      main.getByText(
        "Uses the folder resolved from your project configuration.",
        { exact: false },
      ),
    ).toBeVisible()

    const technical = main
      .locator("details")
      .filter({ hasText: "Technical details" })
    await expect(technical).not.toHaveAttribute("open", "")
    await technical.locator("summary").focus()
    await page.keyboard.press("Enter")
    await expect(technical).toHaveAttribute("open", "")
    await expect(technical).toContainText("ws-001")

    await main
      .getByRole("button", { name: "Edit workspace folder", exact: true })
      .click()
    await main
      .getByRole("textbox", { name: "Workspace folder override" })
      .fill("/workspaces/temporary-override")
    await main.getByRole("button", { name: "Cancel", exact: true }).click()
    await expect(main.getByText("Automatic", { exact: true })).toBeVisible()
    await expect(
      main.getByText("/workspaces/temporary-override", { exact: true }),
    ).not.toBeVisible()
    await expect(
      main.getByRole("button", { name: "Copy SSH command" }),
    ).toBeEnabled()
  })

  test("supports a start/stop playthrough from the workspaces list", async () => {
    const workspaceName = "flow-playthrough"
    await api("workspace_up", {
      source: "https://example.com/flow-playthrough.git",
      workspaceId: workspaceName,
    })

    await expect(page.locator("table")).toContainText(workspaceName, {
      timeout: 10000,
    })

    await page
      .locator("tbody tr")
      .filter({ hasText: workspaceName })
      .first()
      .click()

    await expect(
      page.getByRole("heading", { name: workspaceName }),
    ).toBeVisible({ timeout: 10000 })

    const main = page.locator('[data-slot="sidebar-inset"] main')
    await expect(main).toContainText("Running")

    await page.getByRole("button", { name: /^stop$/i }).click()
    await expect(main).toContainText("Stopping", { timeout: 3000 })
    await expect(main).toContainText("Stopped", { timeout: 10000 })
    await expect(page.getByRole("button", { name: /^stop$/i })).toHaveCount(0)

    await page.getByRole("button", { name: /^start$/i }).click()
    await expect(main).toContainText(/starting|streaming/i, { timeout: 3000 })
    await expect(main).toContainText("Running", { timeout: 10000 })
  })

  test("shows rebuild and delete confirmation flows from the detail page", async () => {
    const workspaceName = "flow-delete-rebuild"
    await api("workspace_up", {
      source: "https://example.com/flow-delete-rebuild.git",
      workspaceId: workspaceName,
    })

    await page.locator("table").waitFor({ timeout: 10000 })
    await expect(
      page.locator("tbody tr").filter({ hasText: workspaceName }).first(),
    ).toBeVisible({ timeout: 10000 })

    await page
      .locator("tbody tr")
      .filter({ hasText: workspaceName })
      .first()
      .click()

    await expect(
      page.getByRole("heading", { name: workspaceName }),
    ).toBeVisible({ timeout: 10000 })

    await page.getByRole("button", { name: /more actions/i }).click()
    await page.getByRole("menuitem", { name: /rebuild/i }).click()

    const rebuildDialog = page
      .locator('[role="dialog"]')
      .filter({ hasText: /rebuild workspace/i })
      .first()
    await expect(rebuildDialog).toBeVisible({ timeout: 5000 })
    await expect(rebuildDialog).toContainText("Rebuild workspace")
    await rebuildDialog.getByRole("button", { name: /^cancel$/i }).click()

    await page.getByRole("button", { name: /more actions/i }).click()
    await page.getByRole("menuitem", { name: /delete/i }).click()

    const deleteDialog = page
      .locator('[role="dialog"]')
      .filter({ hasText: /delete workspace/i })
      .first()
    await expect(deleteDialog).toBeVisible({ timeout: 5000 })
    await expect(deleteDialog).toContainText("Delete workspace")
    await deleteDialog.getByRole("button", { name: /^cancel$/i }).click()
  })
})

test.describe
  .serial("Create Workspace Wizard", () => {
    async function openCreateWorkspaceWizard(page: Page) {
      await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
      await page.locator('[data-slot="sidebar-inset"] main').first().waitFor({
        timeout: 30_000,
      })

      // Support both old/new CTA labels.
      const createWorkspaceButton = page
        .getByRole("button", { name: /create workspace|new workspace/i })
        .first()

      await expect(createWorkspaceButton).toBeVisible({ timeout: 30_000 })
      await expect(createWorkspaceButton).toBeEnabled({ timeout: 30_000 })
      await createWorkspaceButton.click()

      const dialog = page.locator('[role="dialog"]').first()
      await expect(dialog).toBeVisible({ timeout: 10_000 })
      return dialog
    }

    test("should open one form with the source first", async () => {
      const dialog = await openCreateWorkspaceWizard(page)

      await expect(
        dialog.getByRole("textbox", { name: "Repository URL *", exact: true }),
      ).toBeVisible()
      await expect(
        dialog.getByRole("textbox", { name: "Repository URL *", exact: true }),
      ).toBeFocused()
      await expect(
        dialog.getByRole("button", { name: /^create$/i }),
      ).toBeDisabled()
      await expect(dialog).toContainText("Quick Start Templates")

      const gitPanel = dialog.getByTestId("quick-start")
      for (const lang of ["Python", "Node.js", "Go", "Rust", "Java"]) {
        await expect(
          gitPanel.locator("button", { hasText: lang }),
        ).toBeVisible()
      }

      const firstIcon = gitPanel.locator("button img").first()
      await expect(firstIcon).toBeVisible()
      await expect
        .poll(
          () => firstIcon.evaluate((el: HTMLImageElement) => el.naturalWidth),
          { timeout: 10000 },
        )
        .toBeGreaterThan(0)
    })

    test("should fill the form from a template", async () => {
      const dialog = page.locator('[role="dialog"]').first()
      await dialog
        .getByTestId("quick-start")
        .locator("button", { hasText: "Python" })
        .click()

      await expect(dialog.locator('input[placeholder*="github"]')).toHaveValue(
        "https://github.com/microsoft/vscode-remote-try-python",
      )
      await dialog.getByRole("button", { name: /^Name and resources/ }).click()
      await expect(
        dialog.locator('input[placeholder*="derived from source"]'),
      ).toHaveValue("python")
    })

    test("should keep the form usable in a small window", async () => {
      const dialog = page.locator('[role="dialog"]').first()
      const window = await app.browserWindow(page)
      const bounds = await window.evaluate((browserWindow) =>
        browserWindow.getBounds(),
      )
      try {
        await window.evaluate((browserWindow) =>
          browserWindow.setBounds({ width: 1000, height: 700 }),
        )
        const create = dialog.getByRole("button", { name: /^Create$/ })
        await expect
          .poll(() =>
            create.evaluate((element) => {
              const rect = element.getBoundingClientRect()
              return rect.top >= 0 && rect.bottom <= innerHeight
            }),
          )
          .toBe(true)
      } finally {
        await window.evaluate(
          (browserWindow, previousBounds) =>
            browserWindow.setBounds(previousBounds),
          bounds,
        )
      }
    })

    test("should launch workspace and stream output", async () => {
      const dialog = page.locator('[role="dialog"]').first()
      await page.evaluate(() => {
        const target = window as typeof window & {
          workspaceStatusEvents: CapturedWorkspaceStatus[]
        }
        target.workspaceStatusEvents = []
        window.electronAPI?.on("workspace-status", (payload) =>
          target.workspaceStatusEvents.push(payload as CapturedWorkspaceStatus),
        )
      })
      await dialog.getByRole("button", { name: /^create$/i }).click()

      await expect
        .poll(
          () =>
            page.evaluate(() =>
              (
                window as typeof window & {
                  workspaceStatusEvents: CapturedWorkspaceStatus[]
                }
              ).workspaceStatusEvents.some(
                (status) => status.phase === "preparing_devcontainer",
              ),
            ),
          { timeout: 10000 },
        )
        .toBe(true)
      const statuses = await page.evaluate(
        () =>
          (
            window as typeof window & {
              workspaceStatusEvents: CapturedWorkspaceStatus[]
            }
          ).workspaceStatusEvents,
      )
      expect(statuses.map((status) => status.phase)).toContain(
        "preparing_devcontainer",
      )
      await expect(dialog).toContainText("Preparing dev container")

      // On success the "Open Workspace" button appears
      await expect(
        dialog.getByRole("heading", { name: "Workspace ready" }),
      ).toBeVisible({ timeout: 15000 })
      await expect(
        dialog.getByRole("button", { name: /open workspace/i }),
      ).toBeVisible({ timeout: 15000 })
      await dialog
        .getByRole("button", { name: /^close$/i })
        .first()
        .click()
    })

    test("shows the structured failure message and hint", async () => {
      const dialog = await openCreateWorkspaceWizard(page)

      await dialog
        .locator('input[placeholder*="github"]')
        .fill("https://example.com/fail.git")
      await dialog.getByRole("button", { name: /^create$/i }).click()

      await expect(dialog).toContainText("Workspace creation failed", {
        timeout: 15000,
      })
      await expect(dialog).toContainText("The mock image build failed.")
      await expect(dialog).toContainText("Check the build output and retry.")
    })
  })
