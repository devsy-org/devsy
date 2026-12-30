import { execFileSync } from "node:child_process"
import { mkdirSync } from "node:fs"
import type { ElectronApplication } from "@playwright/test"
import { expect, test } from "@playwright/test"
import { launchApp, resetMockState } from "./electron-app.js"

function createRepository(repository: string, bare: boolean, refs: string[]) {
  mkdirSync(repository, { recursive: true })
  const git = (args: string[], input?: string) =>
    execFileSync("git", args, {
      cwd: repository,
      encoding: "utf8",
      input,
      env: {
        ...process.env,
        GIT_AUTHOR_NAME: "Devsy Tests",
        GIT_AUTHOR_EMAIL: "devsy@example.test",
        GIT_COMMITTER_NAME: "Devsy Tests",
        GIT_COMMITTER_EMAIL: "devsy@example.test",
      },
    }).trim()
  git(["init", "--quiet", ...(bare ? ["--bare"] : [])])
  if (refs.length) {
    const tree = git(["mktree"], "")
    const commit = git([
      "-c",
      "commit.gpgSign=false",
      "commit-tree",
      tree,
      "-m",
      "Fixture",
    ])
    git(
      ["update-ref", "--stdin"],
      refs.map((ref) => `create ${ref} ${commit}\n`).join(""),
    )
  }
}

async function setRepositoryPicker(
  app: ElectronApplication,
  repository: string,
) {
  await app.evaluate(({ dialog }, folder) => {
    dialog.showOpenDialog = async () => ({
      canceled: false,
      filePaths: [folder],
    })
  }, repository)
}

test("browses local refs from Verify with the keyboard in a narrow light window", async () => {
  const testInfo = test.info()
  const normal = testInfo.outputPath("normal repo")
  const bare = testInfo.outputPath("bare.git")
  const empty = testInfo.outputPath("empty.git")
  const notGit = testInfo.outputPath("not-a-repository")
  createRepository(normal, false, [
    "refs/devsy/goals/good/evidence",
    "refs/devsy/goals/release-1.2_ok/evidence",
    "refs/devsy/goals/UPPER/evidence",
    "refs/devsy/goals/target/evidence",
    "refs/devsy/goals/legacy.json/evidence",
    `refs/devsy/goals/${"a".repeat(64)}/evidence`,
    "refs/devsy/goals/nested/id/evidence",
    "refs/devsy/goals/wrong/evidence/extra",
    "refs/devsy/goals/missing/other",
    "refs/heads/outside/evidence",
  ])
  createRepository(bare, true, ["refs/devsy/goals/unmet/evidence"])
  createRepository(empty, true, [])
  mkdirSync(notGit)
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ BrowserWindow }) => {
      BrowserWindow.getAllWindows()[0].setContentSize(800, 700)
    })
    const theme = page.getByRole("button", { name: /^(Light|Dark|System)$/ })
    for (let attempt = 0; attempt < 3; attempt++) {
      if ((await theme.textContent())?.trim() === "Light") break
      await theme.click()
    }
    await expect(theme).toHaveText("Light")
    await page.getByRole("link", { name: "Verify", exact: true }).press("Enter")
    await expect(page).toHaveURL(/#\/evidence$/)
    const choose = page.getByRole("button", { name: "Choose repository" })
    const goal = page.getByLabel("Goal ID")
    const commit = page.getByLabel("Required full commit (optional)")
    const saved = page.getByLabel("Saved goal")
    const verify = page.getByRole("button", { name: "Verify evidence" })
    await expect(verify).toBeDisabled()
    await setRepositoryPicker(app, normal)
    await choose.press("Enter")
    await expect(saved.getByRole("option")).toHaveText([
      "Select a goal",
      "good",
      "release-1.2_ok",
    ])
    await page.keyboard.press("Tab")
    await expect(saved).toBeFocused()
    await page.keyboard.press("ArrowDown")
    await expect(goal).toHaveValue("good")
    await expect(page.getByText(/Evidence matches/)).toHaveCount(0)
    await page.keyboard.press("Tab")
    await expect(goal).toBeFocused()
    await goal.press("Enter")
    await expect(page.getByText("Evidence matches · Delivered")).toBeVisible()
    await expect(
      page.getByRole("form", { name: "Evidence verification" }),
    ).toBeInViewport()
    await commit.fill("a".repeat(40))
    await setRepositoryPicker(app, bare)
    await choose.press("Enter")
    await expect(saved.getByRole("option")).toHaveText([
      "Select a goal",
      "unmet",
    ])
    await expect(saved).toHaveValue("")
    await expect(goal).toHaveValue("")
    await expect(commit).toHaveValue("")
    await expect(page.getByText(/Evidence matches/)).toHaveCount(0)
    await saved.selectOption("unmet")
    await verify.press("Enter")
    await expect(
      page.getByText("Evidence matches · Delivery requirement not met"),
    ).toBeVisible()
    await setRepositoryPicker(app, empty)
    await choose.press("Enter")
    await expect(page.getByText(/No saved evidence refs found/)).toBeVisible()
    await expect(saved).toHaveCount(0)
    await setRepositoryPicker(app, notGit)
    await choose.press("Enter")
    await expect(page.getByText(/Could not list local evidence/)).toBeVisible()
    await goal.fill("mismatch")
    await verify.press("Enter")
    await expect(
      page.getByText("Evidence mismatch · Not verified"),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})

test("verifies evidence through the palette and clears changed inputs", async () => {
  resetMockState()
  const { app, page } = await launchApp()
  try {
    await app.evaluate(({ dialog }) => {
      dialog.showOpenDialog = async () => ({
        canceled: false,
        filePaths: ["/example/repository"],
      })
    })
    await page.keyboard.press("Control+k")
    await page
      .getByPlaceholder("Search or run an action...")
      .fill("verify delivery evidence")
    await page
      .getByRole("option", { name: /Verify.*delivery evidence/ })
      .click()
    await page.getByRole("button", { name: "Choose repository" }).click()
    const goal = page.getByLabel("Goal ID")
    const verify = page.getByRole("button", { name: "Verify evidence" })
    await goal.fill("good")
    await verify.click()
    await expect(page.getByText("Evidence matches · Delivered")).toBeVisible()
    const save = page.getByRole("button", { name: "Save private bundle" })
    await expect(save).toHaveCount(0)
    await goal.fill("unmet")
    await expect(page.getByText("Evidence matches · Delivered")).toHaveCount(0)
    await verify.click()
    await expect(
      page.getByText("Evidence matches · Delivery requirement not met"),
    ).toBeVisible()
    await goal.fill("mismatch")
    await verify.click()
    await expect(
      page.getByText("Evidence mismatch · Not verified"),
    ).toBeVisible()
    await expect(save).toHaveCount(0)
    await goal.fill("malformed")
    await verify.click()
    await expect(page.getByRole("alert")).toContainText(
      "could not be completed",
    )
    await goal.fill("error")
    await verify.click()
    await expect(page.getByRole("alert")).toContainText(
      "could not be completed",
    )
    await goal.fill("good")
    await page
      .getByLabel("Required full commit (optional)")
      .fill("a".repeat(40))
    await verify.click()
    await expect(
      page.getByText("Evidence matches · Delivery requirement not met"),
    ).toBeVisible()
  } finally {
    await app.close()
  }
})
