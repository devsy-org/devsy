import { derived, get, writable } from "svelte/store"
import { trackEngagement } from "$lib/analytics.js"
import { terminalCreate, terminalCreateSsh } from "$lib/ipc/terminal.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { workspaceLabel } from "$lib/utils/workspaceLabel.js"
import {
  canOpenTerminal,
  type WorkspaceDestination,
} from "$shared/terminal-destination.js"
import {
  activeContext,
  contextsLoadError,
  contextsLoading,
} from "./contexts.js"
import { addTerminal, terminals } from "./terminals.js"
import { toasts } from "./toasts.js"
import {
  workspaceJobs,
  workspaces,
  workspacesLoadError,
  workspacesLoading,
} from "./workspaces.js"

export const terminalDestinations = derived(
  [
    workspaces,
    workspaceJobs,
    activeContext,
    workspacesLoading,
    workspacesLoadError,
    contextsLoading,
    contextsLoadError,
  ],
  ([list, jobs, context, loading, listError, contextLoading, contextError]) => {
    const pending = loading || contextLoading
    const unavailable = !!(listError || contextError || !context)
    const destinations: WorkspaceDestination[] = []
    if (!pending && !unavailable) {
      for (const ws of list) {
        if (!canOpenTerminal(ws, context, jobs[ws.id])) continue
        destinations.push({
          id: ws.id,
          label: workspaceLabel(ws),
          provider: ws.provider?.name,
          context,
        })
      }
    }
    return { destinations, pending, unavailable }
  },
)

export const terminalLaunching = writable(false)

export async function launchTerminal(
  target?: WorkspaceDestination,
): Promise<string | undefined> {
  if (get(terminalLaunching)) return
  const destination =
    target &&
    get(terminalDestinations).destinations.find(
      ({ id, context }) => id === target.id && context === target.context,
    )
  if (target && !destination) return
  terminalLaunching.set(true)
  try {
    const id = destination
      ? await terminalCreateSsh(destination.id, 80, 24, destination.context)
      : await terminalCreate(80, 24)
    const type = destination ? "ssh" : "shell"
    const label = destination
      ? `SSH: ${destination.label}`
      : `Shell ${get(terminals).reduce((count, session) => count + Number(session.type === "shell"), 1)}`
    addTerminal({
      id,
      type,
      label,
      ...(destination ? { workspaceId: destination.id, destination } : {}),
    })
    trackEngagement("terminal_open", { type })
    return id
  } catch (error) {
    toasts.error(
      `Could not open ${destination?.label ?? "a local shell"}: ${extractErrorMessage(error)}`,
    )
  } finally {
    terminalLaunching.set(false)
  }
}
