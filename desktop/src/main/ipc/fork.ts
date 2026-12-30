import { isAbsolute, join } from "node:path"
import { ipcMain } from "electron"
import { isTrustedSecretIpcSender } from "../secret-ipc-policy.js"
import type { IpcDependencies } from "./dependencies.js"

interface ForkReview {
  source: string
  uid: string
  context: string
  revision: number
  commit: string
}

interface ForkRequest extends ForkReview {
  id: string
  provider: string
  parent: string
}

const validID = (id: string): boolean => /^[a-z0-9-]{1,48}$/.test(id)

function sameReview(review: ForkReview, request: ForkRequest): boolean {
  return (
    review.source === request.source &&
    review.uid === request.uid &&
    review.context === request.context &&
    review.revision === request.revision &&
    review.commit === request.commit
  )
}

function forkFolder(request: ForkRequest): string {
  if (!validID(request.id) || request.id === request.source)
    throw new Error(
      "Enter a different workspace ID using lowercase letters, numbers or dashes, up to 48 characters.",
    )
  if (typeof request.parent !== "string" || !isAbsolute(request.parent))
    throw new Error("Choose a parent directory.")
  return join(request.parent, request.id)
}

export function registerForkIpc(
  deps: IpcDependencies,
  documentURL: string,
): void {
  const { state, cli } = deps
  let review: ForkReview | undefined
  const current = (source: string) =>
    state.workspaceList().find((w) => w.id === source)
  const matches = (r: ForkReview): boolean => {
    const workspace = current(r.source)
    return (
      state.currentContext() === r.context &&
      state.providerIconContextReadRevision() === r.revision &&
      workspace?.uid === r.uid &&
      (workspace.context || "default") === r.context &&
      workspace.status?.toLowerCase() === "running"
    )
  }
  const trusted = (event: Electron.IpcMainInvokeEvent): void => {
    if (!isTrustedSecretIpcSender(event, deps.getMainWindow(), documentURL))
      throw new Error("Fork requires the main application window.")
  }
  ipcMain.handle(
    "workspace_fork_review",
    async (event, args: { source: string }) => {
      trusted(event)
      const { source } = args
      review = undefined
      const workspace = current(source)
      const context = state.currentContext()
      if (
        typeof workspace?.uid !== "string" ||
        !workspace.uid ||
        workspace.status?.toLowerCase() !== "running" ||
        (workspace.context || "default") !== context
      )
        throw new Error(
          "Workspace or context changed. Refresh and review again.",
        )
      const candidate: ForkReview = {
        source,
        uid: workspace.uid,
        context,
        revision: state.providerIconContextReadRevision(),
        commit: "",
      }
      const commit = (
        await cli.runRaw(
          [
            "--context",
            context,
            "--no-status",
            "workspace",
            "exec",
            source,
            "--",
            "git",
            "rev-parse",
            "--verify",
            "HEAD",
          ],
          { allowUnlockPrompt: false },
        )
      ).trim()
      if (
        !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(commit) ||
        !matches(candidate)
      )
        throw new Error(
          "Could not review the workspace commit or the workspace changed. Refresh and review again.",
        )
      review = { ...candidate, commit }
      return review
    },
  )
  ipcMain.handle("workspace_fork", async (event, request: ForkRequest) => {
    trusted(event)
    const reviewed = review
    review = undefined
    if (!reviewed || !sameReview(reviewed, request) || !matches(reviewed))
      throw new Error("Workspace or context changed. Refresh and review again.")
    const folder = forkFolder(request)
    if (
      !state
        .providerList()
        .some((p) => p.name === request.provider && p.state?.initialized)
    )
      throw new Error("Choose an initialized provider.")
    const result = await cli.run<{
      id: string
      provider: string
      commit: string
      folder: string
    }>(
      [
        "--context",
        reviewed.context,
        "workspace",
        "fork",
        reviewed.source,
        "--id",
        request.id,
        "--to",
        request.provider,
        "--workspace-folder",
        folder,
        "--require-commit",
        reviewed.commit,
      ],
      { allowUnlockPrompt: false },
    )
    if (
      result?.id !== request.id ||
      result.provider !== request.provider ||
      result.commit !== reviewed.commit ||
      result.folder !== folder
    )
      throw new Error(
        "Unexpected fork result. Check the workspace list before continuing.",
      )
    if (!matches(reviewed))
      throw new Error(
        "Fork command completed, but the workspace or context changed. Check the workspace list before continuing.",
      )
    await deps.refreshWorkspaces?.()
    return request.id
  })
}
