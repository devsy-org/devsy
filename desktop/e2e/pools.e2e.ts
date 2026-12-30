import { once } from "node:events"
import { mkdirSync, mkdtempSync, rmSync } from "node:fs"
import { createServer } from "node:net"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { createInterface } from "node:readline"
import { expect, test } from "@playwright/test"
import { launchApp } from "./electron-app.js"

const created = "2026-12-28T10:15:00Z"
const base = { v: 1, pool: "builds", created, updated: created }
const sessions = [
  { ...base, id: "p-builds-abcdefghij", state: "busy" },
  { ...base, id: "p-builds-bcdefghijk", state: "queued" },
  {
    ...base,
    id: "p-builds-cdefghijkl",
    state: "reclaiming",
    end_reason: "timeout",
    exit_code: 124,
    ended_at: created,
  },
  {
    ...base,
    id: "p-builds-defghijklm",
    state: "deleted",
    end_reason: "completed",
    exit_code: 0,
    ended_at: created,
  },
]

test("inspect a pool through the candidate CLI without taking over a job", async () => {
  test.skip(process.platform !== "linux", "Pools require Linux")
  const home = mkdtempSync(join(tmpdir(), "pool-"))
  const dir = join(home, "pools", "builds")
  mkdirSync(dir, { recursive: true })
  const requests: { v: number; op: string; request_id?: string }[] = []
  const server = createServer((socket) => {
    createInterface({ input: socket }).once("line", (line) => {
      requests.push(JSON.parse(line))
      const request = requests[requests.length - 1]
      let reply: object
      if (request.op === "status") {
        reply =
          request.request_id === "build-42"
            ? { type: "status", record: sessions[3] }
            : {
                type: "error",
                code: "not_found",
                message: "No matching request",
              }
      } else {
        const firstList =
          requests.filter((entry) => entry.op === "list").length === 1
        reply = {
          type: "list",
          sessions: firstList ? sessions : [],
          truncated: firstList,
        }
      }
      socket.end(`${JSON.stringify(reply)}\n`)
    })
  })
  const previous = process.env.MOCK_POOL_HOME
  try {
    server.listen(join(dir, "pool.sock"))
    await once(server, "listening")
    process.env.MOCK_POOL_HOME = home
    const { app, page } = await launchApp()
    try {
      await page.getByRole("link", { name: "Pools", exact: true }).click()
      const input = page.getByLabel("Pool name")
      await input.fill("--help")
      await expect(
        page.getByRole("button", { name: "Show sessions" }),
      ).toBeDisabled()
      await input.fill("builds")
      await input.press("Enter")
      const table = page.getByRole("table", { name: "Pool sessions" })
      await expect(table.getByRole("row").nth(1)).toContainText("busy")
      await expect(
        table.getByRole("row").filter({ hasText: "deleted" }),
      ).toContainText("Exit 0")
      await expect(page.getByText(/partial list/)).toBeVisible()
      const requestId = page.getByLabel("Find by exact request ID")
      await requestId.fill("build-42")
      await requestId.press("Enter")
      await expect(page.getByText(/State: deleted.*Submitted:/)).toBeVisible()
      await expect(page.getByText(/Exit: 0/)).toBeVisible()
      await requestId.fill("missing")
      await expect(page.getByText(/State: deleted.*Submitted:/)).toHaveCount(0)
      await requestId.press("Enter")
      await expect(page.getByText(/Could not find session/)).toBeVisible()
      await expect(page.getByText(/partial list/)).toBeVisible()
      const search = page.getByRole("searchbox", { name: "Search sessions" })
      await search.fill("timeout")
      await expect(table).toContainText("Exit 124")
      await expect(table).not.toContainText("busy")
      await search.fill("missing")
      await page.getByRole("button", { name: "Clear search" }).click()
      await expect(table).toContainText("busy")
      await page.getByRole("button", { name: "Refresh", exact: true }).click()
      await expect(page.getByText("No sessions yet.")).toBeVisible()
      await expect(page.getByText(/partial list/)).toHaveCount(0)
      await input.fill("offline")
      await expect(requestId).toHaveCount(0)
      await input.press("Enter")
      await expect(page.getByText(/Could not load offline/)).toBeVisible()
      await expect(page.getByText("No sessions yet.")).toHaveCount(0)
      await input.fill("builds")
      await input.press("Enter")
      await expect(page.getByText("No sessions yet.")).toBeVisible()
      expect(requests).toEqual([
        { v: 1, op: "list" },
        { v: 1, op: "status", request_id: "build-42" },
        { v: 1, op: "status", request_id: "missing" },
        { v: 1, op: "list" },
        { v: 1, op: "list" },
      ])
    } finally {
      await app.close()
    }
  } finally {
    if (previous === undefined) delete process.env.MOCK_POOL_HOME
    else process.env.MOCK_POOL_HOME = previous
    server.close()
    rmSync(home, { recursive: true, force: true })
  }
})
