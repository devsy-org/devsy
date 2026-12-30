import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { expect, test } from "@playwright/test"
import { launchApp } from "./electron-app.js"

test("shows local expiry deadlines and imported workspace policy", async () => {
  const directory = mkdtempSync(join(tmpdir(), "inbox-expiry-"))
  const deadline = new Date(Date.now() + 2 * 60 * 60 * 1000)
  const workspace = (id: string, imported: boolean) => ({
    id,
    uid: id,
    status: "Running",
    context: "default",
    provider: { name: "docker" },
    imported,
    expiresAt: deadline.toISOString(),
    onExpiry: "delete",
  })
  writeFileSync(
    join(directory, "devsy-mock-state.json"),
    JSON.stringify({
      providers: {
        docker: {
          config: { name: "docker", options: {} },
          state: { initialized: true },
          default: true,
        },
      },
      workspaces: [workspace("expiring", false), workspace("imported", true)],
    }),
  )
  const tempKey = process.platform === "win32" ? "TEMP" : "TMPDIR"
  const previous = process.env[tempKey]
  process.env[tempKey] = directory
  try {
    const { app, page } = await launchApp()
    try {
      const expiring = page
        .locator('[data-slot="inbox-item"]')
        .filter({ hasText: "expiring" })
      const imported = page
        .locator('[data-slot="inbox-item"]')
        .filter({ hasText: "imported" })
      await expect(expiring).toContainText("Due to be deleted within a day")
      await expect(imported).toContainText("Due to be stopped within a day")
      const localTime = await page.evaluate(
        (timestamp) => new Date(timestamp).toLocaleString(),
        deadline.toISOString(),
      )
      await expect(expiring).toContainText(`Deadline: ${localTime}`)
      await expect(
        expiring.getByRole("button", { name: "Keep a week longer" }),
      ).toBeVisible()
      await page.screenshot({
        path: test.info().outputPath("inbox-expiry.png"),
      })
    } finally {
      await app.close()
    }
  } finally {
    if (previous === undefined) delete process.env[tempKey]
    else process.env[tempKey] = previous
    rmSync(directory, { recursive: true, force: true })
  }
})
