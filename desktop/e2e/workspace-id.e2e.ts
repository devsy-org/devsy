import { writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

test("keeps the summary and actions visible while using a narrow window", async () => {
  resetMockState()
  writeFileSync(
    join(tmpdir(), "devsy-mock-state.json"),
    JSON.stringify({
      providers: Object.fromEntries(
        ["docker", "incus"].map((name) => [
          name,
          {
            config: { name, options: {} },
            state: { initialized: true },
            default: name === "docker",
          },
        ]),
      ),
      workspaces: [],
      tasks: {},
      deletedTasks: {},
    }),
  )
  const previous = process.env.DEVSY_IMAGE_CATALOG_URL
  process.env.DEVSY_IMAGE_CATALOG_URL = "data:application/json,{}"
  const { app, page } = await launchApp().finally(() => {
    if (previous === undefined) delete process.env.DEVSY_IMAGE_CATALOG_URL
    else process.env.DEVSY_IMAGE_CATALOG_URL = previous
  })
  const window = await app.browserWindow(page)
  const bounds = await window.evaluate((browserWindow) =>
    browserWindow.getBounds(),
  )
  try {
    await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
    await page
      .getByRole("button", { name: "Create workspace", exact: true })
      .click()
    const dialog = page.getByRole("dialog")
    await window.evaluate((browserWindow) =>
      browserWindow.setBounds({ width: 650, height: 700 }),
    )
    const source = dialog.getByLabel("Repository URL *")
    await source.fill("https://example.com/first.git")
    const summary = dialog.locator('[aria-label="Launch summary"]')
    await expect(summary).toContainText("first")
    await source.fill("https://example.com/second.git")
    await expect(summary).toContainText("second")
    await expect(summary).toContainText("docker")
    await dialog
      .getByRole("button", { name: "incus", exact: true })
      .press("Enter")
    await expect(summary).toContainText("incus")
    const section = dialog.getByRole("button", { name: /^Editor and agents/ })
    await section.focus()
    await page.keyboard.press("Enter")
    await expect(section).toHaveAttribute("aria-expanded", "true")
    await dialog.locator("#workspace-ide-picker").press("Enter")
    await page.getByPlaceholder("Search IDEs...").fill("Zed")
    await page.keyboard.press("Enter")
    await expect(summary).toContainText("Zed")
    const agent = dialog.getByRole("checkbox", { name: /Claude Code/ })
    await agent.press("Space")
    await expect(summary).toContainText("Claude Code")
    await agent.press("Space")
    await expect(summary).not.toContainText("Claude Code")
    const create = dialog.getByRole("button", { name: "Create", exact: true })
    await expect(create).toBeInViewport()
    await expect(summary).toBeInViewport()
    await expect(create).toBeEnabled()
    await create.focus()
    await page.keyboard.press("Shift+Tab")
    await expect(
      dialog.getByRole("button", { name: "Cancel", exact: true }),
    ).toBeFocused()
    await page.keyboard.press("Tab")
    await expect(create).toBeFocused()
    await page.screenshot({
      path: test.info().outputPath("launch-summary.png"),
    })
  } finally {
    resetMockState()
    await window.evaluate(
      (browserWindow, previous) => browserWindow.setBounds(previous),
      bounds,
    )
    await app.close()
  }
})

for (const [kind, source] of [
  ["git", "https://example.com/Backend.git"],
  ["local", "/var/home/dev/Projects/Backend"],
]) {
  test(`validates explicit IDs and preserves the ${kind} source`, async () => {
    resetMockState()
    let app: ElectronApplication | undefined
    try {
      const launched = await launchApp()
      app = launched.app
      const page = launched.page
      await page.click('[data-sidebar="sidebar"] a[href="#/workspaces"]')
      await page
        .getByRole("button", { name: "Create workspace", exact: true })
        .click()
      const dialog = page.getByRole("dialog")
      if (kind === "local")
        await dialog.getByText("Local Directory", { exact: true }).click()
      await dialog
        .getByLabel(
          kind === "local" ? "Local Directory *" : "Repository URL *",
          { exact: true },
        )
        .fill(source)
      await dialog.getByRole("button", { name: /^Name and resources/ }).click()
      const name = dialog.getByLabel("Workspace ID", { exact: true })
      const summary = dialog.locator('[aria-label="Launch summary"]')
      await expect(summary).toContainText("backend")
      await expect(summary).toContainText("docker")
      await expect(summary).toContainText("Editor")
      await expect(summary).toContainText("Agents")
      await name.fill("test-workspace")
      await expect(summary).toContainText("test-workspace")
      await expect(
        dialog.getByRole("button", { name: "Create", exact: true }),
      ).toBeDisabled()
      await name.fill("backend")
      await expect(name).toHaveValue("backend")
      await name.fill("Backend")
      await expect(name).toHaveValue("Backend")
      await expect(name).toHaveAttribute("aria-invalid", "true")
      await expect(name).toHaveAttribute(
        "aria-describedby",
        "workspace-name-invalid",
      )
      await expect(dialog.locator("#workspace-name-invalid")).toContainText(
        'Try "backend"',
      )
      const create = dialog.getByRole("button", { name: "Create", exact: true })
      await expect(create).toBeDisabled()
      await name.fill("backend")
      await expect(create).toBeEnabled()
      await create.click()
      await expect
        .poll(async () =>
          page.evaluate(async () => {
            const snapshot = (await window.electronAPI.invoke(
              "workspace_snapshot",
            )) as {
              workspaces: Array<{
                id: string
                source?: { gitRepository?: string }
              }>
              jobs: Record<string, { state: string }>
            }
            const workspace = snapshot.workspaces.find(
              (entry) => entry.id === "backend",
            )
            return {
              state: snapshot.jobs.backend?.state,
              source: workspace?.source?.gitRepository,
            }
          }),
        )
        .toEqual({ state: "succeeded", source })
    } finally {
      await app?.close()
    }
  })
}
