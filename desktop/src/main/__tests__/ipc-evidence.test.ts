import { execFileSync } from "node:child_process"
import { mkdtempSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, resolve } from "node:path"
import { beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("electron", () => ({
  dialog: { showSaveDialog: vi.fn() },
  ipcMain: { handle: vi.fn() },
}))

import { dialog, type IpcMainInvokeEvent, ipcMain } from "electron"
import type { IpcDependencies } from "../ipc/dependencies.js"
import { registerEvidenceIpc } from "../ipc/evidence.js"

const request = { repository: "/repo", goalId: "goal", commit: "" }
const record = {
  id: "goal",
  outcome: "delivered",
  matches: true,
  problems: [],
}

const event = { senderFrame: {} } as IpcMainInvokeEvent
const fullCommit = "a".repeat(40)
const exactRequest = { ...request, commit: fullCommit }
const destination = resolve("private delivery.bundle")
const bundleReply = { id: "goal", commit: fullCommit, path: destination }
const showSaveDialog = vi.mocked(dialog.showSaveDialog)

beforeEach(() => {
  showSaveDialog.mockReset()
  showSaveDialog.mockResolvedValue({ canceled: false, filePath: destination })
})

function setup(stdout: string, code: number) {
  const runStreaming = vi.fn(async (_args, onLine, onExit) => {
    onLine(stdout, "stdout")
    onExit(code)
  })
  registerEvidenceIpc({
    cli: { runStreaming },
    getMainWindow: () => null,
  } as unknown as IpcDependencies)
  return {
    runStreaming,
    verify: (input = request) => invoke("evidence_verify", input),
    bundle: (input = exactRequest) => invoke("evidence_bundle", input),
  }
}

function invoke(channel: string, input?: object, sender = event) {
  const handler = vi
    .mocked(ipcMain.handle)
    .mock.calls.findLast(([name]) => name === channel)?.[1]
  if (!handler) throw new Error("Missing handler")
  return handler(sender, input)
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

describe("private evidence bundle", () => {
  it("binds the save to the verified repository, goal, commit and frame", async () => {
    const { verify, bundle, runStreaming } = setup(JSON.stringify(record), 0)
    await expect(bundle()).rejects.toThrow("Verify delivery")
    await verify()
    await expect(bundle(request)).rejects.toThrow("Verify delivery")
    await expect(
      verify({ ...request, commit: `${fullCommit}\n` }),
    ).rejects.toThrow("Invalid")
    await verify(exactRequest)
    for (const changed of [
      { repository: "/other" },
      { goalId: "other" },
      { commit: "b".repeat(40) },
    ]) {
      await expect(bundle({ ...exactRequest, ...changed })).rejects.toThrow(
        "Verify delivery",
      )
    }
    await expect(
      invoke("evidence_bundle", exactRequest, {
        senderFrame: {},
      } as IpcMainInvokeEvent),
    ).rejects.toThrow("Verify delivery")
    expect(showSaveDialog).not.toHaveBeenCalled()
    expect(runStreaming).toHaveBeenCalledTimes(2)
  })

  it("uses only the native destination and confirms the CLI's exact result", async () => {
    const { verify, runStreaming } = setup(JSON.stringify(record), 0)
    await verify(exactRequest)
    runStreaming.mockImplementationOnce(async (_args, onLine, onExit) => {
      onLine(JSON.stringify(bundleReply), "stdout")
      onExit(0)
    })
    await expect(
      invoke("evidence_bundle", { ...exactRequest, path: "/renderer" }),
    ).resolves.toEqual({ status: "saved", path: destination })
    expect(runStreaming.mock.calls[1][0]).toEqual([
      "agent",
      "bundle",
      `--require-commit=${fullCommit}`,
      `--output=${destination}`,
      "--result-format=json",
      "--",
      "/repo",
      "goal",
    ])
  })

  it("identifies a shallow clone without forwarding the CLI diagnostic", async () => {
    const { verify, bundle, runStreaming } = setup(JSON.stringify(record), 0)
    await verify(exactRequest)
    runStreaming.mockImplementationOnce(async (_args, _onLine, onExit) => {
      onExit(1, { code: "bundle_shallow_clone", message: "private detail" })
    })
    await expect(bundle()).resolves.toEqual({ status: "shallow" })
  })

  it("does not start the CLI after canceling or replacing the verification during the dialog", async () => {
    const { verify, bundle, runStreaming } = setup(JSON.stringify(record), 0)
    await verify(exactRequest)
    showSaveDialog.mockResolvedValueOnce({
      canceled: true,
      filePath: destination,
    })
    await expect(bundle()).resolves.toEqual({ status: "canceled" })
    const pending = Promise.withResolvers<{
      canceled: boolean
      filePath: string
    }>()
    showSaveDialog.mockReturnValueOnce(pending.promise)
    const save = bundle()
    await invoke("evidence_clear")
    await verify(exactRequest)
    pending.resolve({ canceled: false, filePath: destination })
    await expect(save).resolves.toEqual({ status: "canceled" })
    expect(runStreaming).toHaveBeenCalledTimes(2)
  })

  it.each([
    { code: 1, result: bundleReply },
    { code: 0, result: { ...bundleReply, id: "other" } },
    { code: 0, result: { ...bundleReply, commit: "c".repeat(40) } },
    { code: 0, result: { ...bundleReply, path: `${destination}.other` } },
  ])(
    "does not report a failed or unrelated CLI result as saved ($code, $result)",
    async ({ code, result }) => {
      const { verify, bundle, runStreaming } = setup(JSON.stringify(record), 0)
      await verify(exactRequest)
      runStreaming.mockImplementationOnce(async (_args, onLine, onExit) => {
        onLine(JSON.stringify(result), "stdout")
        onExit(code)
      })
      await expect(bundle()).rejects.toThrow("Could not save")
      expect(runStreaming).toHaveBeenCalledTimes(2)
    },
  )
})
