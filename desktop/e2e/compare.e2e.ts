import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import type { ElectronApplication, Page } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

const STATE = join(tmpdir(), "devsy-mock-compare.json")
const PROVIDERS_STATE = join(tmpdir(), "devsy-mock-state.json")

interface MockState {
  comparisons: Record<
    string,
    {
      pid: number
      candidates: Array<{ id: string; tree?: string; branch?: string }>
    }
  >
  release: boolean
  matrix?: {
    name: string
    candidate: string
    tree: string
    providers: string[]
    command: string
  }
}

function mockState(): MockState {
  return JSON.parse(readFileSync(STATE, "utf8")) as MockState
}

function release(): void {
  writeFileSync(STATE, JSON.stringify({ ...mockState(), release: true }))
}

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

async function quit(running: ElectronApplication): Promise<void> {
  const child = running.process()
  const exited = new Promise<void>((resolve) => {
    child.once("exit", () => resolve())
  })
  await running
    .evaluate(({ app }) => {
      app.quit()
    })
    .catch(() => {})
  await exited
}

async function open(page: Page, route: string): Promise<void> {
  await page.evaluate((hash) => {
    location.hash = hash
  }, route)
}

async function start(page: Page, task: string): Promise<void> {
  await open(page, "/compare")
  await page.getByRole("button", { name: "New comparison" }).first().click()
  await page.locator("#compare-source").fill("/repo")
  await page.locator("#compare-task").fill(task)
  await page.getByRole("button", { name: "Claude Code" }).click()
  await page.getByRole("button", { name: "Codex" }).click()
  await page.getByRole("button", { name: "Start comparison" }).click()
}

test.describe("Compare agents", () => {
  let app: ElectronApplication | undefined
  let page: Page

  test.beforeEach(async () => {
    resetMockState()
    try {
      unlinkSync(STATE)
    } catch {}
    const launched = await launchApp()
    app = launched.app
    page = launched.page
  })

  test.afterEach(async () => {
    await app?.close()
    app = undefined
  })

  test("rechecks a reviewed candidate only when requested", async () => {
    await start(page, "Recheck change")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    await expect(page.locator('[data-slot="diff-view"]')).toContainText("Hello")
    const form = page.getByRole("form", { name: "Recheck candidate" })
    await form
      .getByLabel("Provider", { exact: true })
      .selectOption({ index: 1 })
    await form.getByLabel("Test command").fill("npm test")
    await form.getByRole("button", { name: "Run recheck" }).click()
    await expect(form.getByRole("status")).toContainText("Passed on")
    await form.getByLabel("Test command").fill("npm run check")
    await expect(form.getByRole("status")).toHaveCount(0)
    expect(
      mockState().comparisons["recheck-change"].candidates.every(
        (entry) => !entry.branch,
      ),
    ).toBe(true)
  })

  test("rechecks a saved tree across providers with the keyboard at a narrow width", async () => {
    writeFileSync(
      PROVIDERS_STATE,
      JSON.stringify({
        providers: Object.fromEntries(
          ["docker", "offline", "remote", "uninitialized"].map((name) => [
            name,
            {
              config: { name, options: {} },
              state: { initialized: name !== "uninitialized" },
              default: name === "docker",
            },
          ]),
        ),
        workspaces: [],
        tasks: {},
        deletedTasks: {},
      }),
    )
    await page.reload()
    await start(page, "Check portability")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    await expect(page.locator('[data-slot="diff-view"]')).toContainText("Hello")
    await page.setViewportSize({ width: 520, height: 770 })
    expect(await page.evaluate(() => window.innerWidth)).toBe(520)
    const form = page.getByRole("form", { name: "Recheck candidate" })
    const mode = form.getByRole("checkbox", { name: "Check across providers" })
    await mode.press("Space")
    await expect(mode).toBeChecked()
    await expect(
      form.getByRole("checkbox", { name: "uninitialized" }),
    ).toHaveCount(0)
    const run = form.getByRole("button", { name: "Run recheck" })
    const command = form.getByRole("textbox", { name: "Test command" })
    await command.fill("npm test")
    await expect(run).toBeDisabled()
    for (const provider of ["offline", "docker", "remote"]) {
      const choice = form.getByRole("checkbox", { name: provider, exact: true })
      await choice.press("Space")
      await expect(choice).toBeChecked()
    }
    expect(mockState().matrix).toBeUndefined()
    await command.press("Tab")
    await expect(run).toBeFocused()
    await run.press("Enter")
    const results = form.getByRole("list", { name: "Provider results" })
    await expect(results.getByRole("listitem")).toHaveText([
      /offline\s+Not run.*Preparation failed.*devsy agent compare check/s,
      /docker\s+Passed/,
      /remote\s+Failed.*Workspace cleanup failed/s,
    ])
    await results.scrollIntoViewIfNeeded()
    await page.screenshot({
      path: test.info().outputPath("provider-results.png"),
      animations: "disabled",
    })
    expect(
      await form.evaluate(
        (element) => element.scrollWidth === element.clientWidth,
      ),
    ).toBe(true)
    expect(mockState().matrix).toEqual({
      name: "check-portability",
      candidate: "claude",
      tree: "a".repeat(40),
      providers: ["offline", "docker", "remote"],
      command: "npm test",
    })
    expect(
      mockState().comparisons["check-portability"].candidates.every(
        (entry) => !entry.branch,
      ),
    ).toBe(true)
    await form
      .getByRole("checkbox", { name: "remote", exact: true })
      .press("Space")
    await expect(results).toHaveCount(0)
  })

  test("binds the review action to the selected candidate and blocks pairwise keeps", async () => {
    await start(page, "Choose a candidate")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    const change = page.locator('section[aria-label="Change"]')
    const selector = page.getByRole("region", { name: "Select candidate" })
    await expect(change.locator('[data-slot="diff-view"]')).toContainText(
      "Hello",
    )
    await expect(change).toContainText("Provider docker")
    await expect(change).toContainText("Tests")
    await selector.getByRole("button", { name: /codex/ }).click()
    await expect(change).toContainText("What codex changed")
    await expect(
      selector.getByRole("button", { name: /codex/ }),
    ).toHaveAttribute("aria-pressed", "true")
    await change.getByRole("button", { name: "claude", exact: true }).click()
    await expect(
      change.getByRole("button", { name: "Keep this one" }),
    ).toBeDisabled()
    await expect(change).toContainText("cannot be kept")
    await change.getByRole("button", { name: "Your code" }).click()
    await expect(
      change.getByRole("button", { name: "Keep this one" }),
    ).toBeEnabled()
    await change.getByRole("button", { name: "Keep this one" }).click()
    await expect(page.getByRole("dialog")).toContainText("Keep codex")
  })

  test("starts a comparison, shows the change and keeps one result", async () => {
    await start(page, "Say hello")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "2 of 2 ready to review",
    )
    await expect(page.locator('[data-slot="diff-view"]')).toContainText("Hello")
    await page.getByRole("button", { name: "Keep this one" }).click()
    const dialog = page.getByRole("dialog")
    await dialog.getByRole("button", { name: "Keep", exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(page.locator('[data-slot="compare-kept"]')).toContainText(
      "compare/say-hello-claude",
    )
  })

  test("refuses a changed tree and requires another review", async () => {
    await start(page, "Review again")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    await expect(page.locator('[data-slot="diff-view"]')).toContainText("Hello")
    const candidate = page.locator('[data-candidate="claude"]')
    await page.getByRole("button", { name: "Keep this one" }).click()
    const state = mockState()
    const changed = state.comparisons["review-again"].candidates.find(
      (entry) => entry.id === "claude",
    )
    if (!changed) throw new Error("Missing comparison candidate")
    changed.tree = "b".repeat(40)
    writeFileSync(STATE, JSON.stringify(state))
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "Keep", exact: true })
      .click()
    await expect(
      page.getByRole("button", { name: "Keep this one" }),
    ).toBeDisabled()
    expect(
      mockState().comparisons["review-again"].candidates.find(
        (entry) => entry.id === "claude",
      )?.branch,
    ).toBeUndefined()
    await page.reload()
    await expect(page.locator('[data-slot="diff-view"]')).toContainText("Hello")
    await expect(
      candidate.getByRole("button", { name: "View change" }),
    ).toBeEnabled()
    await candidate.getByRole("button", { name: "View change" }).click()
    await expect(
      page.getByRole("button", { name: "Keep this one" }),
    ).toBeEnabled()
    await page.getByRole("button", { name: "Keep this one" }).click()
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "Keep", exact: true })
      .click()
    await expect(page.locator('[data-slot="compare-kept"]')).toContainText(
      "compare/review-again-claude",
    )
  })

  test("previews individual tries and retains placement after start and resume", async () => {
    writeFileSync(
      PROVIDERS_STATE,
      JSON.stringify({
        providers: {
          docker: {
            config: { name: "docker", options: {} },
            state: { initialized: true },
            default: true,
          },
          remote: {
            config: { name: "remote", options: {} },
            state: { initialized: true },
            default: false,
          },
        },
        workspaces: [],
        tasks: {},
        deletedTasks: {},
      }),
    )
    await open(page, "/compare")
    await page.reload()
    await page.getByRole("button", { name: "New comparison" }).first().click()
    await page.locator("#compare-source").fill("/repo")
    await page.locator("#compare-task").fill("Placement")
    await page.getByRole("button", { name: "Codex" }).click()
    await page.getByLabel("Tries per agent").fill("2")
    await expect(
      page.getByLabel("Provider for codex-2").locator("option[value=remote]"),
    ).toHaveCount(1)
    await page.getByLabel("Provider for codex-2").selectOption("remote")
    await page.getByLabel("Test command (optional)").fill("npm test")
    const summary = page.getByRole("region", { name: "Launch summary" })
    await expect(summary).toContainText("Workspaces: 2")
    await expect(summary).toContainText("docker (1 reassigned)")
    const preview = page.getByRole("button", { name: "Preview workspaces" })
    await preview.focus()
    await page.keyboard.press("Enter")
    const targets = page.getByRole("list", { name: "Planned workspaces" })
    await expect(targets.getByRole("listitem")).toHaveText([
      "codex-1 on docker cmp-placement-codex-1",
      "codex-2 on remote cmp-placement-codex-2",
    ])
    await expect(summary.getByRole("status")).toContainText(
      "Up to 3 at once. Tests requested.",
    )
    await expect(preview).toBeFocused()
    await expect(targets.getByRole("listitem").first()).toBeInViewport()
    expect(existsSync(STATE)).toBe(false)
    await page.getByRole("button", { name: "Start comparison" }).click()
    await expect(page.locator('[data-candidate="codex-1"]')).toContainText(
      "Provider docker",
    )
    await expect(page.locator('[data-candidate="codex-2"]')).toContainText(
      "Provider remote",
    )
    await page.getByRole("button", { name: "Stop", exact: true }).click()
    await expect(
      page.getByRole("button", { name: "Finish the rest" }),
    ).toBeVisible()
    await page.getByRole("button", { name: "Finish the rest" }).click()
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
      { timeout: 15000 },
    )
    await expect(page.locator('[data-candidate="codex-2"]')).toContainText(
      "Provider remote",
    )
    release()
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "2 of 2 ready to review",
    )
  })

  test("retries a failed preview and clears resolved workspaces after an edit in a narrow light window", async () => {
    const previousTheme = await page.evaluate(() => {
      const current = localStorage.getItem("devsy-theme")
      localStorage.setItem("devsy-theme", "light")
      return current
    })
    await open(page, "/compare")
    await page.reload()
    await page.setViewportSize({ width: 680, height: 600 })
    await expect(page.locator("html")).not.toHaveClass(/\bdark\b/)
    await page.getByRole("button", { name: "New comparison" }).click()
    const form = page.getByRole("form", { name: "New comparison" })
    const source = form.getByLabel("Repository")
    await source.fill("/not-a-repository")
    await form.getByLabel("Task").fill("Fix the greeting")
    await form.getByRole("button", { name: "Codex" }).click()
    const preview = form.getByRole("button", { name: "Preview workspaces" })
    await preview.click()
    await expect(form.getByRole("alert")).toContainText("Not a git repository")
    await expect(
      form.getByRole("button", { name: "Start comparison" }),
    ).toBeEnabled()
    await source.fill("/repo")
    await expect(form.getByRole("alert")).toHaveCount(0)
    await form.getByLabel("Tries per agent").fill("8")
    await preview.click()
    const targets = form.getByRole("list", { name: "Planned workspaces" })
    await expect(targets.getByRole("listitem")).toHaveCount(8)
    await expect(targets).toContainText("cmp-fix-the-greeting-codex-8")
    await expect(form.getByRole("status")).toContainText("No tests requested.")
    await expect
      .poll(() => form.evaluate((node) => node.scrollWidth - node.clientWidth))
      .toBeLessThanOrEqual(1)
    await preview.focus()
    await page.keyboard.press("Tab")
    await expect(form.getByRole("button", { name: "Cancel" })).toBeFocused()
    await page.keyboard.press("Tab")
    await expect(targets).toBeFocused()
    await page.keyboard.press("End")
    await expect
      .poll(() => targets.evaluate((node) => node.scrollTop))
      .toBeGreaterThan(0)
    await form.getByLabel("Test command (optional)").fill("npm test")
    await expect(targets).toHaveCount(0)
    expect(existsSync(STATE)).toBe(false)
    await page.evaluate((theme) => {
      if (theme === null) localStorage.removeItem("devsy-theme")
      else localStorage.setItem("devsy-theme", theme)
    }, previousTheme)
  })

  test("stops a running comparison", async () => {
    await start(page, "Stop me")
    await page.getByRole("button", { name: "Stop", exact: true }).click()
    await expect(page.locator('[data-candidate="codex"]')).toContainText(
      "Stopped",
    )
    await expect(page.getByRole("button", { name: "Delete" })).toBeEnabled()
  })

  test("keeps a run going when the app quits and shows it again", async () => {
    await start(page, "Outlive the app")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    const { pid } = mockState().comparisons["outlive-the-app"]

    await quit(app as ElectronApplication)
    app = undefined
    expect(alive(pid)).toBe(true)

    const relaunched = await launchApp()
    app = relaunched.app
    page = relaunched.page
    await open(page, "/compare/outlive-the-app")
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "0 of 2 finished",
    )
    release()
    await expect(page.locator('[data-slot="compare-summary"]')).toHaveText(
      "2 of 2 ready to review",
    )
  })
})

test.describe("Compare agents without a default provider", () => {
  let app: ElectronApplication | undefined

  test.beforeEach(() => {
    resetMockState()
    try {
      unlinkSync(STATE)
    } catch {}
    process.env.MOCK_NO_DEFAULT_PROVIDER = "1"
  })

  test.afterEach(async () => {
    delete process.env.MOCK_NO_DEFAULT_PROVIDER
    await app?.close()
    app = undefined
  })

  test("starts on the only ready provider of a fresh app", async () => {
    const launched = await launchApp()
    app = launched.app
    await start(launched.page, "Fresh app")
    await expect(
      launched.page.locator('[data-slot="compare-summary"]'),
    ).toHaveText("0 of 2 finished")
    release()
    await expect(
      launched.page.locator('[data-slot="compare-summary"]'),
    ).toHaveText("2 of 2 ready to review")
  })
})
