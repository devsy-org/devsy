import { trackEngagement } from "$lib/analytics.js"
import { workspaceStop, workspaceUp } from "$lib/ipc/commands.js"
import { terminalCreateSsh } from "$lib/ipc/terminal.js"
import { goto } from "$lib/router.js"
import { getWorkspaceFolder } from "$lib/stores/settings.js"
import { addTerminal, requestedTerminal } from "$lib/stores/terminals.js"
import { toasts } from "$lib/stores/toasts.js"
import type { Workspace } from "$lib/types/index.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { workspaceLabel } from "$lib/utils/workspaceLabel.js"
import {
  type WorkspaceJob,
  workspaceJobBusy,
  workspaceJobInterruptible,
} from "$shared/workspace-operation.js"

const STOPPED_STATUSES = new Set(["", "stopped", "notfound", "failed"])

export interface WorkspaceActions {
  start: boolean
  stop: boolean
  editor: boolean
  terminal: boolean
}

export function availableActions(
  workspace: Workspace,
  job?: WorkspaceJob,
): WorkspaceActions {
  const status = workspace.status?.toLowerCase() ?? ""
  const running = status === "running"
  const busy = workspaceJobBusy(job)
  const interruptible = workspaceJobInterruptible(job)
  const idle = running && !busy
  return {
    start: STOPPED_STATUSES.has(status) && !busy,
    stop: interruptible || idle,
    editor: idle && (workspace.ide?.name ?? "none") !== "none",
    terminal: idle,
  }
}

export async function startWorkspace(workspace: Workspace): Promise<void> {
  try {
    await workspaceUp({
      source: workspace.id,
      workspaceFolder: getWorkspaceFolder(workspace.id) || undefined,
    })
  } catch (err) {
    reportFailure("start", workspace, err)
  }
}

export async function stopWorkspace(workspace: Workspace): Promise<void> {
  try {
    await workspaceStop(workspace.id)
  } catch (err) {
    reportFailure("stop", workspace, err)
  }
}

export async function openWorkspaceEditor(workspace: Workspace): Promise<void> {
  const ide = workspace.ide?.name
  trackEngagement("ide_open", { ide })
  toasts.success(`Opening ${workspaceLabel(workspace)} in your editor`)
  try {
    await workspaceUp({
      source: workspace.id,
      ide,
      ideLaunch: "auto",
      workspaceFolder: getWorkspaceFolder(workspace.id) || undefined,
    })
  } catch (err) {
    reportFailure("open the editor for", workspace, err)
  }
}

export async function openWorkspaceTerminal(
  workspace: Workspace,
): Promise<void> {
  try {
    const id = await terminalCreateSsh(workspace.id, 80, 24)
    addTerminal({
      id,
      label: `SSH: ${workspaceLabel(workspace)}`,
      type: "ssh",
      workspaceId: workspace.id,
    })
    requestedTerminal.set(id)
    trackEngagement("terminal_open", { type: "ssh" })
    goto("/terminals")
  } catch (err) {
    reportFailure("connect to", workspace, err)
  }
}

function reportFailure(verb: string, workspace: Workspace, err: unknown): void {
  toasts.error(
    `Failed to ${verb} ${workspaceLabel(workspace)}: ${extractErrorMessage(err)}`,
  )
}
