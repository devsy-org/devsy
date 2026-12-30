import { readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { expect, test } from "@playwright/test"
import {
  launchApp,
  resetAgentTaskCache,
  resetMockState,
} from "./electron-app.js"

const file = join(tmpdir(), "devsy-mock-agent.json")

function task(extra: Record<string, boolean> = {}) {
  writeFileSync(
    file,
    JSON.stringify([
      {
        workspace: "test-workspace",
        name: "review",
        task: "Review the greeting",
        status: "done",
        turn: 1,
        started: "2026-01-01T00:00:00Z",
        files: 1,
        added: 1,
        removed: 1,
        ...extra,
      },
    ]),
  )
}

test.beforeEach(() => {
  resetMockState()
  resetAgentTaskCache()
})

test.afterEach(() => rmSync(file, { force: true }))

for (const surface of ["Inbox", "Activity"] as const) {
  test(`${surface} requires a visible review before discard`, async () => {
    task()
    const { app, page } = await launchApp()
    try {
      await page.evaluate(
        (route) => {
          location.hash = route
        },
        surface === "Inbox" ? "/" : "/workspaces/test-workspace",
      )
      const section =
        surface === "Inbox"
          ? page
              .locator('[data-slot="inbox-item"]')
              .filter({ hasText: "Review the greeting" })
          : page.locator('[data-slot="background-agents"]')
      const discard = section.getByRole("button", {
        name: "Discard",
        exact: true,
      })
      if (surface === "Inbox") await expect(discard).toHaveCount(0)
      else await expect(discard).toBeDisabled()
      await section.getByRole("button", { name: "Review changes" }).click()
      await expect(section.getByText("+Hello")).toBeVisible()
      await expect(discard).toBeEnabled()
      await discard.click()
      await page
        .getByRole("dialog")
        .getByRole("button", {
          name: surface === "Inbox" ? "Discard changes" : "Discard",
          exact: true,
        })
        .click()
      await expect
        .poll(() => JSON.parse(readFileSync(file, "utf8"))[0].discarded)
        .toBe(true)
    } finally {
      await app.close()
    }
  })
}

for (const failure of ["oldHelper", "large"] as const) {
  test(`discard stays disabled when review is ${failure}`, async () => {
    task({ [failure]: true })
    const { app, page } = await launchApp()
    try {
      await page.evaluate(() => {
        location.hash = "/workspaces/test-workspace"
      })
      const section = page.locator('[data-slot="background-agents"]')
      await section.getByRole("button", { name: "Review changes" }).click()
      await expect(
        page.getByText(
          failure === "large"
            ? "A complete review is unavailable. Update Devsy or review the changes outside Desktop."
            : /Review unsupported/,
        ),
      ).toBeVisible()
      await expect(
        section.getByRole("button", { name: "Discard" }),
      ).toBeDisabled()
      expect(
        JSON.parse(readFileSync(file, "utf8"))[0].discarded,
      ).toBeUndefined()
    } finally {
      await app.close()
    }
  })
}
