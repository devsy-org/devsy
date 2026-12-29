import { chmodSync, mkdirSync, mkdtempSync, rmSync, unlinkSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import type { ElectronApplication, Page } from "@playwright/test"
import { _electron as electron } from "@playwright/test"

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..")

let testHome: string | undefined
const pageErrors: Error[] = []

function isolatedHome(): string {
  if (testHome) return testHome
  const home = mkdtempSync(join(tmpdir(), "devsy-e2e-home-"))
  mkdirSync(join(home, ".devsy"))
  process.once("exit", () => rmSync(home, { recursive: true, force: true }))
  testHome = home
  return home
}

export async function launchApp(): Promise<{
  app: ElectronApplication
  page: Page
}> {
  // Point the app at the mock devsy script via environment variable.
  // CliRunner detects .cjs extension and runs it through node directly,
  // so this works on all platforms without platform-specific wrappers.
  const mockBinary = resolve(ROOT, "e2e/fixtures/mock-devsy.cjs")
  if (process.platform !== "win32") {
    chmodSync(mockBinary, 0o755)
  }

  const home = isolatedHome()
  const app = await electron.launch({
    args: [
      `--user-data-dir=${join(home, "user-data")}`,
      resolve(ROOT, "dist/main/index.js"),
    ],
    env: {
      ...process.env,
      HOME: home,
      USERPROFILE: home,
      XDG_CONFIG_HOME: join(home, ".config"),
      NODE_ENV: "test",
      DEVSY_DISABLE_DAEMON: "true",
      DEVSY_CLI_PATH: mockBinary,
    },
  })
  if (process.env.DEBUG_E2E) {
    app.process().stdout?.on("data", (data) => process.stdout.write(data))
    app.process().stderr?.on("data", (data) => process.stderr.write(data))
  }

  const page = await app.firstWindow()
  await failOnPageErrors(app, page)
  await page.waitForLoadState("domcontentloaded")
  await page.locator('[data-sidebar="sidebar"]').waitFor({ timeout: 10000 })

  // Wait for the watcher to poll the mock CLI and populate data
  // The watcher polls every 3 seconds - wait for at least one cycle
  await page.waitForTimeout(4000)

  return { app, page }
}

async function failOnPageErrors(
  app: ElectronApplication,
  page: Page,
): Promise<void> {
  page.on("pageerror", (error) => pageErrors.push(error))
  pageErrors.push(...(await page.pageErrors({ filter: "all" })))

  const close = app.close.bind(app)
  app.close = async () => {
    await close()
    const errors = pageErrors.splice(0)
    if (errors.length > 0) {
      const details = errors.map((error) => error.stack ?? error.message)
      throw new Error(`The app threw during the test:\n${details.join("\n")}`)
    }
  }
}

export async function openSettingsSection(
  page: Page,
  href: string,
): Promise<void> {
  await page.click('[data-sidebar="sidebar"] a[href="#/settings"]')
  await page.click(`nav[aria-label="Settings"] a[href="${href}"]`)
}

export function resetAgentTaskCache(): void {
  try {
    unlinkSync(join(isolatedHome(), "user-data", "agent-tasks.json"))
  } catch {}
}

export function resetMockState(): void {
  try {
    unlinkSync(join(tmpdir(), "devsy-mock-state.json"))
  } catch {
    // File doesn't exist, that's fine
  }
}
