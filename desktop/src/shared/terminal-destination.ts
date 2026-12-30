import type { WorkspaceJob } from "./workspace-operation.js"

export interface WorkspaceDestination {
  id: string
  label: string
  provider?: string
  context: string
}

interface WorkspaceStatus {
  context?: string
  status?: string
  statusError?: string
}

export function canOpenTerminal(
  workspace: WorkspaceStatus | undefined,
  context: string,
  job?: WorkspaceJob,
): boolean {
  return (
    workspace?.context === context &&
    workspace.status?.toLowerCase() === "running" &&
    !workspace.statusError &&
    job?.state !== "running" &&
    job?.state !== "reconciling"
  )
}
