import { execFileSync } from "node:child_process"
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs"
import { join, resolve } from "node:path"
import {
  type ElectronApplication,
  _electron as electron,
  expect,
  type Page,
  test,
} from "@playwright/test"

const goalId = "sample-delivery"
const evidenceRef = `refs/devsy/goals/${goalId}/evidence`
const branchRef = `refs/heads/goal/${goalId}`

function createDelivery(repository: string) {
  mkdirSync(repository)
  const git = (args: string[], input?: string) =>
    execFileSync("git", ["-C", repository, ...args], {
      env: {
        ...process.env,
        GIT_CONFIG_NOSYSTEM: "1",
        GIT_CONFIG_GLOBAL: process.platform === "win32" ? "NUL" : "/dev/null",
      },
      encoding: "utf8",
      input,
    }).trim()
  git(["init", "--quiet", "--template="])
  const tree = git(["mktree"], "")
  const makeCommit = (message: string) =>
    git([
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.invalid",
      "commit-tree",
      tree,
      "-m",
      message,
    ])
  const commit = makeCommit("Sample delivery")
  const other = makeCommit("Different delivery")
  git(["update-ref", branchRef, commit])
  git(["update-ref", evidenceRef, commit])
  return { commit, other, git }
}

async function configurePickers(app: ElectronApplication, repository: string) {
  await app.evaluate(({ BrowserWindow, dialog }, folder) => {
    BrowserWindow.getAllWindows()[0].setContentSize(800, 700)
    dialog.showOpenDialog = async () => ({
      canceled: false,
      filePaths: [folder],
    })
    dialog.showSaveDialog = () => {
      const { promise, resolve } =
        Promise.withResolvers<Electron.SaveDialogReturnValue>()
      Object.assign(dialog.showSaveDialog, { finish: resolve })
      return promise
    }
  }, repository)
}

async function acceptPicker(app: ElectronApplication, filePath: string | null) {
  await app.evaluate(({ dialog }, output) => {
    const finish = Reflect.get(dialog.showSaveDialog, "finish")
    if (typeof finish !== "function")
      throw new Error("Save picker did not open")
    Reflect.deleteProperty(dialog.showSaveDialog, "finish")
    finish({ canceled: output === null, filePath: output ?? "" })
  }, filePath)
}

async function screenshot(page: Page, name: string) {
  const path = process.env.DEVSY_EXPORT_SCREENSHOTS
    ? join(process.env.DEVSY_EXPORT_SCREENSHOTS, name)
    : test.info().outputPath(name)
  await page.evaluate(() => document.fonts.ready.then(() => true))
  await page.screenshot({ path, animations: "disabled" })
}

test("saves verified delivery only after choosing a new private local file", async () => {
  const outputPath = (...segments: string[]) =>
    test.info().outputPath(...segments)
  const repository = outputPath("example repo")
  const home = outputPath("home")
  mkdirSync(join(home, ".devsy"), { recursive: true, mode: 0o700 })
  const delivery = createDelivery(repository)
  const destination = outputPath("sample export.bundle")
  const stale = outputPath("stale.bundle")
  const changed = outputPath("changed.bundle")
  const app = await electron.launch({
    args: [
      `--user-data-dir=${join(home, "user-data")}`,
      resolve(import.meta.dirname, "../dist/main/index.js"),
    ],
    env: {
      ...process.env,
      HOME: home,
      USERPROFILE: home,
      XDG_CONFIG_HOME: join(home, ".config"),
      NODE_ENV: "test",
      DEVSY_DISABLE_DAEMON: "true",
      DEVSY_CLI_PATH: resolve(
        import.meta.dirname,
        "fixtures/mock-private-delivery.cjs",
      ),
    },
  })
  try {
    const page = await app.firstWindow()
    await configurePickers(app, repository)
    await page.getByRole("link", { name: "Verify", exact: true }).press("Enter")
    await page.getByRole("button", { name: "Choose repository" }).press("Enter")
    await page.getByLabel("Saved goal").selectOption(goalId)
    const commit = page.getByLabel("Required full commit (optional)")
    const verify = page.getByRole("button", { name: "Verify evidence" })
    const save = page.getByRole("button", { name: "Save private bundle" })
    const saving = page.getByRole("button", { name: "Saving…" })
    const savedNotice = page
      .getByRole("status")
      .filter({ hasText: "Saved private bundle to" })
    const error = page
      .getByRole("alert")
      .filter({ hasText: "Could not save the bundle" })

    await test.step("require the delivered commit, not just matching evidence", async () => {
      await verify.press("Enter")
      await expect(page.getByText("Evidence matches · Delivered")).toBeVisible()
      await expect(save).toHaveCount(0)
      await commit.fill(delivery.other)
      await verify.press("Enter")
      await expect(
        page.getByText("Evidence matches · Delivery requirement not met"),
      ).toBeVisible()
      await expect(save).toHaveCount(0)
      await commit.fill(delivery.commit)
      await verify.press("Enter")
      await expect(save).toBeEnabled()
      await expect(save).toHaveAccessibleDescription(
        /Git history, logs and images may be private/,
      )
      await screenshot(page, "verify-private-bundle-ready.png")
    })

    await test.step("cancel without a file, then save the exact delivery by keyboard", async () => {
      await save.press("Enter")
      await expect(saving).toBeDisabled()
      await acceptPicker(app, null)
      await expect(save).toBeEnabled()
      expect(existsSync(destination)).toBe(false)
      await expect(savedNotice).toHaveCount(0)
      await save.press("Enter")
      await expect(saving).toBeDisabled()
      await acceptPicker(app, destination)
      await expect(savedNotice).toContainText(destination)
      expect(delivery.git(["bundle", "list-heads", destination])).toContain(
        `${delivery.commit} ${branchRef}`,
      )
      await screenshot(page, "verify-private-bundle-saved.png")
    })

    await test.step("keep an existing file and refuse a changed Git delivery", async () => {
      const occupied = outputPath("occupied.bundle")
      writeFileSync(occupied, "keep this")
      await save.press("Enter")
      await expect(saving).toBeDisabled()
      await acceptPicker(app, occupied)
      await expect(error).toBeVisible()
      await expect(error).not.toContainText("unshallow")
      expect(readFileSync(occupied, "utf8")).toBe("keep this")
      await expect(savedNotice).toHaveCount(0)
      await screenshot(page, "verify-private-bundle-error.png")
      await save.press("Enter")
      await expect(saving).toBeDisabled()
      delivery.git(["update-ref", evidenceRef, delivery.other])
      await acceptPicker(app, changed)
      await expect(error).toBeVisible()
      expect(existsSync(changed)).toBe(false)
      delivery.git(["update-ref", evidenceRef, delivery.commit])
    })

    await test.step("discard a selected destination if the inputs changed while the picker was open", async () => {
      await save.press("Enter")
      await expect(saving).toBeDisabled()
      await commit.fill(delivery.other)
      await expect(saving).toHaveCount(0)
      await commit.fill(delivery.commit)
      await verify.press("Enter")
      await expect(saving).toBeDisabled()
      await acceptPicker(app, stale)
      await expect(save).toBeEnabled()
      expect(existsSync(stale)).toBe(false)
      await expect(savedNotice).toHaveCount(0)
      await expect(error).toHaveCount(0)
    })
  } finally {
    await app.close()
  }
})
