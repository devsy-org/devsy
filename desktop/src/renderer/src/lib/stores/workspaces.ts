import { derived, get, writable } from "svelte/store"
import { workspaceSnapshot } from "$lib/ipc/commands.js"
import { onWorkspacesChanged } from "$lib/ipc/events.js"
import type { UnlistenFn } from "$lib/ipc/types.js"
import { goto } from "$lib/router.js"
import type {
  Workspace,
  WorkspaceJob,
  WorkspaceStatus,
} from "$lib/types/index.js"
import { workspaceLogsRoute } from "$shared/app-route.js"
import { friendlyError } from "$shared/friendly-error.js"
import {
  workspaceConfirmedToast,
  workspaceFailedHeadline,
} from "$shared/workspace-operation.js"
import { activeContext } from "./contexts.js"
import { toasts } from "./toasts.js"

export const workspaces = writable<Workspace[]>([])
export const workspacesLoading = writable(true)
export const workspacesLoadError = writable<string | undefined>(undefined)
export const workspaceJobs = writable<Record<string, WorkspaceJob>>({})
export const watchedLaunch = writable<string | undefined>(undefined)
export const workspaceStatuses = derived(workspaceJobs, ($jobs) => {
  const statuses: Record<string, WorkspaceStatus> = {}
  for (const [id, job] of Object.entries($jobs)) {
    if (job.status)
      statuses[id] = {
        ...job.status,
        workspaceId: id,
        commandId: job.commandId,
      }
  }
  return statuses
})

/** Pins View logs to the failed run (and step) when the CLI recorded one. */
function failureLogsRoute(
  id: string,
  list: Workspace[],
  job: WorkspaceJob,
): string {
  if (!job.runId) return `/workspaces/${id}?tab=logs`
  return workspaceLogsRoute(id, {
    context:
      list.find((workspace) => workspace.id === id)?.context ||
      get(activeContext) ||
      "default",
    runId: job.runId,
    invocationId: job.failedInvocationId,
  })
}

let unlisten: UnlistenFn | null = null
let lifecycle = 0
let revision = -1
let seeded = false
const notified = new Set<string>()
const failureToasts = new Map<string, { commandId: string; toastId: string }>()

function dismissStaleFailures(
  listed: { id: string }[],
  jobs: Record<string, WorkspaceJob>,
) {
  for (const [id, failure] of failureToasts) {
    const superseded = jobs[id] && jobs[id].commandId !== failure.commandId
    if (!superseded && listed.some((workspace) => workspace.id === id)) continue
    toasts.dismiss(failure.toastId)
    failureToasts.delete(id)
  }
}

function apply(
  updated: Workspace[],
  jobs: Record<string, WorkspaceJob>,
  nextRevision: number,
  notify: boolean,
  loadError?: string,
) {
  if (nextRevision <= revision) return
  revision = nextRevision
  workspacesLoadError.set(loadError)
  const shouldNotify = notify && seeded
  seeded = true
  const pending = Object.entries(jobs).filter(
    ([id, job]) =>
      !updated.some((workspace) => workspace.id === id) &&
      (job.state === "running" ||
        !!job.logError ||
        (job.activity === "creating" && job.state !== "succeeded")),
  )
  const listed = [...updated, ...pending.map(([id]) => ({ id }))]
  workspaces.set(listed)
  workspaceJobs.set(jobs)
  dismissStaleFailures(listed, jobs)
  notifyFinishedJobs(updated, jobs, shouldNotify)
}

function notifyFinishedJobs(
  updated: Workspace[],
  jobs: Record<string, WorkspaceJob>,
  shouldNotify: boolean,
) {
  for (const [id, job] of Object.entries(jobs)) {
    if (job.state === "running" || job.state === "reconciling") continue
    if (!shouldNotify || notified.has(job.commandId)) {
      notified.add(job.commandId)
      continue
    }
    notified.add(job.commandId)
    if (job.state === "failed") {
      if (get(watchedLaunch) === id) continue
      const toastId = toasts.error(
        `${id}: ${workspaceFailedHeadline(job.activity)} - ${friendlyError(job.failure)?.summary ?? job.error ?? "Workspace operation failed"}`,
        {
          sticky: true,
          action: {
            label: "View logs",
            onClick: () => goto(failureLogsRoute(id, updated, job)),
          },
        },
      )
      failureToasts.set(id, { commandId: job.commandId, toastId })
    } else toasts.success(`${id}: ${workspaceConfirmedToast(job.activity)}`)
  }
}

export async function initWorkspaces() {
  destroyWorkspaces()
  const epoch = lifecycle
  revision = -1
  workspacesLoading.set(true)
  try {
    const stop = await onWorkspacesChanged(
      (updated, jobs, nextRevision, loadError) => {
        if (epoch === lifecycle)
          apply(updated, jobs, nextRevision, true, loadError)
      },
    )
    if (epoch !== lifecycle) {
      stop()
      return
    }
    unlisten = stop
    const snapshot = await workspaceSnapshot()
    if (epoch === lifecycle)
      apply(
        snapshot.workspaces,
        snapshot.jobs,
        snapshot.revision,
        false,
        snapshot.loadError,
      )
  } catch {
    // Main process may be unavailable during shutdown/browser preview.
  } finally {
    if (epoch === lifecycle) workspacesLoading.set(false)
  }
}

export function destroyWorkspaces() {
  failureToasts.clear()
  lifecycle++
  notified.clear()
  seeded = false
  unlisten?.()
  unlisten = null
}

export async function reloadWorkspaces() {
  const epoch = lifecycle
  try {
    const snapshot = await workspaceSnapshot()
    if (epoch === lifecycle)
      apply(
        snapshot.workspaces,
        snapshot.jobs,
        snapshot.revision,
        false,
        snapshot.loadError,
      )
  } catch {
    return
  }
}
