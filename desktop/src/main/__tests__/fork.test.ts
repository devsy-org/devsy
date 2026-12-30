import { join } from "node:path"
import { beforeEach, expect, it, vi } from "vitest"
import type { IpcDependencies } from "../ipc/dependencies.js"
import { registerForkIpc } from "../ipc/fork.js"

const handlers = new Map<string, (...args: never[]) => unknown>()
vi.mock("electron", () => ({
  ipcMain: {
    handle: (name: string, fn: (...args: never[]) => unknown) =>
      handlers.set(name, fn),
  },
}))
vi.mock("../secret-ipc-policy.js", () => ({
  isTrustedSecretIpcSender: () => true,
}))
const sha = "a".repeat(40)
let context = "default"
let revision = 0
let workspace = {
  id: "source",
  uid: "uid",
  context: "default",
  status: "Running",
}
let runRaw = vi.fn()
let run = vi.fn()

beforeEach(() => {
  handlers.clear()
  context = "default"
  revision = 0
  workspace = {
    id: "source",
    uid: "uid",
    context: "default",
    status: "Running",
  }
  runRaw = vi.fn().mockResolvedValueOnce(`${sha}\n`).mockResolvedValue("")
  run = vi.fn().mockResolvedValue({
    id: "copy",
    provider: "docker",
    commit: sha,
    folder: join("/tmp/parent", "copy"),
  })
  registerForkIpc(
    {
      state: {
        currentContext: () => context,
        providerIconContextReadRevision: () => revision,
        workspaceList: () => [workspace],
        providerList: () => [{ name: "docker", state: { initialized: true } }],
      },
      cli: { runRaw, run },
      getMainWindow: () => null,
      refreshWorkspaces: vi.fn(),
    } as unknown as IpcDependencies,
    "file:///app",
  )
})

async function review() {
  return (await handlers.get("workspace_fork_review")?.(
    {} as never,
    { source: "source" } as never,
  )) as Record<string, unknown>
}
async function fork(request: Record<string, unknown>) {
  return await handlers.get("workspace_fork")?.({} as never, request as never)
}
function request(reviewed: Record<string, unknown>) {
  return { ...reviewed, id: "copy", provider: "docker", parent: "/tmp/parent" }
}

it("inspects only fixed git HEAD and forks with the reviewed commit and context", async () => {
  const reviewed = await review()
  expect(runRaw.mock.calls[0][0]).toEqual([
    "--context",
    "default",
    "--no-status",
    "workspace",
    "exec",
    "source",
    "--",
    "git",
    "rev-parse",
    "--verify",
    "HEAD",
  ])
  expect(await fork(request(reviewed))).toBe("copy")
  expect(run.mock.calls[0][0]).toEqual([
    "--context",
    "default",
    "workspace",
    "fork",
    "source",
    "--id",
    "copy",
    "--to",
    "docker",
    "--workspace-folder",
    join("/tmp/parent", "copy"),
    "--require-commit",
    sha,
  ])
})

it.each(["../escape", "", "UPPER", "a".repeat(49), "source"])(
  "rejects invalid ID %s before a fork",
  async (id) => {
    const reviewed = await review()
    await expect(fork({ ...request(reviewed), id })).rejects.toThrow()
    expect(run).not.toHaveBeenCalled()
  },
)

it.each(["context", "workspace", "stopped", "provider"])(
  "rejects stale or invalid %s",
  async (change) => {
    const reviewed = await review()
    if (change === "context") {
      context = "other"
      revision++
    }
    if (change === "workspace") workspace.uid = "another"
    if (change === "stopped") workspace.status = "Stopped"
    await expect(
      fork({
        ...request(reviewed),
        provider: change === "provider" ? "missing" : "docker",
      }),
    ).rejects.toThrow()
    expect(run).not.toHaveBeenCalled()
  },
)

it("does not retry an operational failure without a new review", async () => {
  const reviewed = await review()
  run.mockRejectedValueOnce(new Error("commit changed"))
  await expect(fork(request(reviewed))).rejects.toThrow("commit changed")
  await expect(fork(request(reviewed))).rejects.toThrow("review again")
  expect(run).toHaveBeenCalledTimes(1)
})

it("refuses an unrelated successful reply", async () => {
  const reviewed = await review()
  run.mockResolvedValueOnce({
    id: "other",
    provider: "docker",
    commit: sha,
    folder: join("/tmp/parent", "copy"),
  })
  await expect(fork(request(reviewed))).rejects.toThrow(
    "Unexpected fork result",
  )
  expect(run).toHaveBeenCalledTimes(1)
})

it("rejects a missing commit or unsupported exec", async () => {
  runRaw.mockReset().mockResolvedValue("not a commit")
  await expect(review()).rejects.toThrow()
  expect(runRaw).toHaveBeenCalledTimes(1)
})
