import { readFileSync, renameSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

const workspaces = [
  {
    id: "docs-01",
    displayName: "Docs editor",
    context: "default",
    status: "Running",
    provider: { name: "docker" },
  },
  {
    id: "review-02",
    displayName: "Review box",
    context: "default",
    status: "Running",
    provider: { name: "incus" },
  },
  {
    id: "stopped-03",
    context: "default",
    status: "Stopped",
    provider: { name: "docker" },
  },
  {
    id: "stale-04",
    context: "default",
    status: "Running",
    terminalStatusUnavailable: true,
  },
  {
    id: "foreign-05",
    context: "staging",
    status: "Running",
    provider: { name: "docker" },
  },
]

function seed(context: string, inventory = workspaces) {
  const fixture = join(tmpdir(), "devsy-mock-state.json")
  writeFileSync(
    `${fixture}.new`,
    JSON.stringify({
      providers: {},
      workspaces: inventory,
      terminalContext: context,
    }),
  )
  renameSync(`${fixture}.new`, fixture)
}

test.skip(process.platform !== "linux", "uses the POSIX CLI fixture as a PTY")

test("chooses a terminal destination by keyboard and keeps its identity as tabs and contexts change", async () => {
  seed("default")
  process.env.MOCK_TERMINAL_DESTINATIONS = "1"
  const { app, page } = await launchApp().finally(() => {
    delete process.env.MOCK_TERMINAL_DESTINATIONS
  })
  try {
    const window = await app.browserWindow(page)
    await window.evaluate((browserWindow) =>
      browserWindow.setContentSize(800, 700),
    )
    const sidebar = page.locator('[data-sidebar="sidebar"]')
    await sidebar.locator('a[href="#/terminals"]').click()
    const search = page.getByRole("searchbox", {
      name: "Search running workspaces",
    })
    const running = page.getByRole("region", { name: "Running workspaces" })
    const docs = running.getByRole("button", {
      name: /Docs editor.*docs-01.*docker/,
    })
    const review = running.getByRole("button", {
      name: /Review box.*review-02.*incus/,
    })
    await expect(running.getByRole("button")).toHaveCount(2)
    await expect(docs).toBeInViewport()
    await expect(
      page.getByRole("button", { name: "Local shell" }),
    ).toBeInViewport()

    const theme = page.getByRole("button", { name: /^(Light|Dark|System)$/ })
    for (const mode of ["Light", "Dark"]) {
      for (let attempt = 0; attempt < 3; attempt++) {
        if ((await theme.textContent())?.trim() === mode) break
        await theme.click()
      }
      await expect(theme).toHaveText(mode)
      await expect(page.locator("html")).toHaveClass(
        mode === "Dark" ? /\bdark\b/ : /^(?!.*\bdark\b)/,
      )
      await page.screenshot({
        animations: "disabled",
        path: test.info().outputPath(`destinations-${mode.toLowerCase()}.png`),
      })
    }

    await search.fill("INCUS")
    await expect(review).toBeVisible()
    await expect(docs).toBeHidden()
    await search.fill("docs-01")
    await expect(review).toBeHidden()
    await expect(docs).toBeVisible()
    await search.fill("missing")
    await expect(running.getByRole("status")).toHaveText(
      "No running workspaces match your search.",
    )
    await search.fill("docs editor")
    await page.keyboard.press("Tab")
    await expect(docs).toBeFocused()
    await page.keyboard.press("Enter")
    await page.keyboard.press("Enter")

    const active = page.getByLabel("Active destination")
    const output = page.locator(".xterm-rows:visible")
    await expect(output).toContainText("Fixture connected to docs-01 (default)")
    const log = join(tmpdir(), "fixture-terminal-launches")
    expect(readFileSync(log, "utf8")).toBe("docs-01 (default)\n")
    await page.getByRole("tab", { name: /SSH: Docs editor/ }).dblclick()
    const rename = page.getByRole("tab").getByRole("textbox")
    await rename.fill("Scratch")
    await rename.press("Enter")
    const scratch = page.getByRole("tab", { name: /Scratch/ })
    await expect(scratch).toHaveAttribute("aria-selected", "true")
    await expect(active).toContainText(
      "Docs editor · docs-01 · docker · default",
    )

    const add = page.getByRole("button", { name: "New terminal" })
    await add.press("Enter")
    const dialog = page.getByRole("dialog", { name: "New terminal" })
    await expect(dialog).toBeVisible()
    const chooserSearch = dialog.getByRole("searchbox")
    await chooserSearch.fill("review-02")
    await expect(
      dialog.getByRole("button", { name: /Review box/ }),
    ).toBeVisible()
    await page.screenshot({
      path: test.info().outputPath("destinations-toolbar.png"),
    })
    await chooserSearch.press("Escape")
    await expect(dialog).toBeHidden()
    await expect(add).toBeFocused()

    await add.press("Enter")
    seed("staging")
    await expect(
      dialog.getByRole("button", { name: "foreign-05 docker", exact: true }),
    ).toBeVisible()
    await expect(
      dialog.getByRole("button", { name: /Review box/ }),
    ).toBeHidden()
    const local = dialog.getByRole("button", { name: "Local shell" })
    seed(
      "staging",
      workspaces.filter(({ context }) => context !== "staging"),
    )
    await expect(dialog.getByRole("status")).toContainText(
      "No running workspaces are available in this context",
    )
    await local.press("Enter")
    await expect(dialog).toBeHidden()
    await expect(active).toHaveText("Local shell · This computer")
    await page.getByRole("button", { name: "Close Shell 1" }).click()
    await expect(scratch).toHaveAttribute("aria-selected", "true")
    await expect(active).toContainText(
      "Docs editor · docs-01 · docker · default",
    )
    await expect(output).toContainText("Fixture connected to docs-01 (default)")
    expect(readFileSync(log, "utf8")).toBe("docs-01 (default)\n")

    seed("default")
    await sidebar.locator('a[href="#/workspaces"]').click()
    await page
      .getByRole("button", { name: "Open terminal in Review box" })
      .click()
    await expect(page).toHaveURL(/#\/terminals$/)
    await expect(
      page.getByRole("tab", { name: /SSH: Review box/ }),
    ).toHaveAttribute("aria-selected", "true")
    await expect(scratch).toBeVisible()
    await expect(active).toHaveText("Workspace: review-02")
    await expect(output).toContainText(
      "Fixture connected to review-02 (default)",
    )
  } finally {
    await app.close()
    resetMockState()
  }
})
