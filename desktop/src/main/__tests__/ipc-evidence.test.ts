import { execFileSync } from "node:child_process"
import { mkdtempSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { describe, expect, it, vi } from "vitest"

vi.mock("electron", () => ({ ipcMain: { handle: vi.fn() } }))

import { ipcMain } from "electron"
import type { IpcDependencies } from "../ipc/dependencies.js"
import { registerEvidenceIpc } from "../ipc/evidence.js"

const request = { repository: "/repo", goalId: "goal", commit: "" }
const record = {
  id: "goal",
  outcome: "delivered",
  matches: true,
  problems: [],
}

function setup(stdout: string, code: number) {
  const runStreaming = vi.fn(async (_args, onLine, onExit) => {
    onLine(stdout, "stdout")
    onExit(code)
  })
  registerEvidenceIpc({ cli: { runStreaming } } as unknown as IpcDependencies)
  return {
    runStreaming,
    verify: (input = request) => invoke("evidence_verify", input),
  }
}

function invoke(channel: string, input: object) {
  const handler = vi
    .mocked(ipcMain.handle)
    .mock.calls.findLast(([name]) => name === channel)?.[1]
  if (!handler) throw new Error("Missing handler")
  return handler({} as never, input)
}

it("reports a discovery failure instead of showing a partial list when ref output exceeds the bound", async () => {
  setup("", 0)
  const repository = mkdtempSync(join(tmpdir(), "evidence-many-refs-"))
  const git = (args: string[], input?: string) =>
    execFileSync("git", args, {
      cwd: repository,
      input,
      encoding: "utf8",
    }).trim()
  try {
    git(["init", "--bare", "--quiet"])
    const tree = git(["mktree"], "")
    const refs = Array.from(
      { length: 3000 },
      (_, i) =>
        `create refs/devsy/goals/${String(i).padStart(63, "x")}/evidence ${tree}\n`,
    ).join("")
    git(["update-ref", "--stdin"], refs)
    git(["pack-refs", "--all"])
    await expect(invoke("evidence_discover", { repository })).rejects.toThrow(
      "Could not list local evidence",
    )
  } finally {
    rmSync(repository, { recursive: true, force: true })
  }
})

describe("evidence verification", () => {
  it("preserves status and builds the read-only command", async () => {
    const { verify, runStreaming } = setup(JSON.stringify(record), 0)
    await expect(verify()).resolves.toMatchObject({ status: "delivered" })
    expect(runStreaming.mock.calls[0][0]).toEqual([
      "agent",
      "verify",
      "--from-git=goal",
      "--require-delivered",
      "--result-format=json",
      "--",
      "/repo",
    ])
  })
  it("distinguishes intact unmet evidence and a mismatch", async () => {
    await expect(
      setup(JSON.stringify({ ...record, outcome: "rejected" }), 3).verify(),
    ).resolves.toMatchObject({ status: "unmet" })
    await expect(
      setup(
        JSON.stringify({ ...record, matches: false, problems: ["changed"] }),
        2,
      ).verify(),
    ).resolves.toMatchObject({ status: "mismatch" })
  })
  it("rejects errors, malformed, mismatched and contradictory replies", async () => {
    for (const [value, code] of [
      ["bad", 0],
      [JSON.stringify(record), 1],
      [JSON.stringify({ ...record, id: "other" }), 0],
      [JSON.stringify({ ...record, problems: null }), 0],
      [JSON.stringify({ ...record, outcome: "rejected" }), 0],
      [JSON.stringify(record), 3],
    ] as const) {
      await expect(setup(value, code).verify()).rejects.toThrow()
    }
  })
  it("passes and validates a required full commit", async () => {
    const commit = "a".repeat(40)
    const { verify, runStreaming } = setup(JSON.stringify(record), 3)
    await expect(verify({ ...request, commit })).resolves.toMatchObject({
      status: "unmet",
    })
    expect(runStreaming.mock.calls[0][0]).toContain(
      `--require-commit=${commit}`,
    )
    await expect(verify({ ...request, commit: "abc" })).rejects.toThrow()
    const sha256 = "b".repeat(64)
    await expect(
      setup(JSON.stringify(record), 0).verify({ ...request, commit: sha256 }),
    ).resolves.toMatchObject({ status: "delivered" })
  })
})
