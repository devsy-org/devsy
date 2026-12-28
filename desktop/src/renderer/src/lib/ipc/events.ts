import type {
  CommandProgress,
  Context,
  Machine,
  Provider,
  ProviderJob,
  Workspace,
  WorkspaceJob,
  WorkspaceStatus,
} from "$lib/types/index.js"
import type { AgentTaskList } from "$shared/agent-tasks.js"
import type { AppNavigationRequest } from "$shared/app-route.js"
import type { ExpiryPrompt } from "$shared/expiry.js"
import { listen } from "./bridge.js"
import type { UnlistenFn } from "./types.js"

export type UpdateStateValue =
  | "idle"
  | "checking"
  | "available"
  | "downloading"
  | "downloaded"
  | "up-to-date"
  | "not-available"
  | "error"

export type UpdateErrorCode =
  | "dev-mode"
  | "unsupported"
  | "network"
  | "feed-error"
  | "verification"
  | "channel-missing"
  | "not-eligible"
  | "install-failed"

export interface UpdateProgress {
  percent: number
  bytesPerSecond: number
  transferred: number
  total: number
}

export type UpdateStatus =
  | {
      state: "idle"
      currentVersion: string
    }
  | {
      state: "checking"
      currentVersion: string
    }
  | {
      state: "up-to-date" | "not-available"
      currentVersion: string
      lastCheckedAt?: number
      feedVersion?: string
      code?: UpdateErrorCode
    }
  | {
      state: "available"
      currentVersion: string
      availableVersion: string
      releaseNotes?: string
      releaseName?: string
      code?: UpdateErrorCode
    }
  | {
      state: "downloading"
      currentVersion: string
      availableVersion: string
      progress: UpdateProgress
    }
  | {
      state: "downloaded"
      currentVersion: string
      availableVersion: string
      releaseNotes?: string
      releaseName?: string
    }
  | {
      state: "error"
      currentVersion: string
      availableVersion?: string
      code: UpdateErrorCode
      error: string
    }

export const EVENT_NAMES = {
  APP_NAVIGATION_REQUEST: "app-navigation-request",
  WORKSPACES_CHANGED: "workspaces-changed",
  PROVIDERS_CHANGED: "providers-changed",
  MACHINES_CHANGED: "machines-changed",
  CONTEXTS_CHANGED: "contexts-changed",
  COMMAND_PROGRESS: "command-progress",
  WORKSPACE_STATUS: "workspace-status",
  UPDATE_STATUS: "update-status",
  APP_SETTINGS_CHANGED: "app-settings-changed",
} as const

interface WorkspacesPayload {
  revision: number
  workspaces: Workspace[]
  jobs?: Record<string, WorkspaceJob>
  loadError?: string
}
interface ProvidersPayload {
  providers: Provider[]
  jobs?: Record<string, ProviderJob>
  loadError?: string
}
interface MachinesPayload {
  machines: Machine[]
  loadError?: string
}
interface ContextsPayload {
  contexts: Context[]
  activeContext: string
  loadError?: string
}

export function onWorkspacesChanged(
  callback: (
    workspaces: Workspace[],
    jobs: Record<string, WorkspaceJob>,
    revision: number,
    loadError?: string,
  ) => void,
): Promise<UnlistenFn> {
  return listen<WorkspacesPayload>(EVENT_NAMES.WORKSPACES_CHANGED, (event) => {
    callback(
      event.payload.workspaces,
      event.payload.jobs ?? {},
      event.payload.revision,
      event.payload.loadError,
    )
  })
}

export function onProvidersChanged(
  callback: (
    providers: Provider[],
    jobs: Record<string, ProviderJob>,
    loadError?: string,
  ) => void,
): Promise<UnlistenFn> {
  return listen<ProvidersPayload>(EVENT_NAMES.PROVIDERS_CHANGED, (event) => {
    callback(
      event.payload.providers,
      event.payload.jobs ?? {},
      event.payload.loadError,
    )
  })
}

export function onMachinesChanged(
  callback: (machines: Machine[], loadError?: string) => void,
): Promise<UnlistenFn> {
  return listen<MachinesPayload>(EVENT_NAMES.MACHINES_CHANGED, (event) => {
    callback(event.payload.machines, event.payload.loadError)
  })
}

export function onContextsChanged(
  callback: (
    contexts: Context[],
    activeContext: string,
    loadError?: string,
  ) => void,
): Promise<UnlistenFn> {
  return listen<ContextsPayload>(EVENT_NAMES.CONTEXTS_CHANGED, (event) => {
    callback(
      event.payload.contexts,
      event.payload.activeContext,
      event.payload.loadError,
    )
  })
}

export function onCommandProgress(
  callback: (progress: CommandProgress) => void,
): Promise<UnlistenFn> {
  return listen<CommandProgress>(EVENT_NAMES.COMMAND_PROGRESS, (event) => {
    callback(event.payload)
  })
}

export function onAppNavigationRequest(
  callback: (request: AppNavigationRequest) => void,
): Promise<UnlistenFn> {
  return listen<AppNavigationRequest>(
    EVENT_NAMES.APP_NAVIGATION_REQUEST,
    (event) => callback(event.payload),
  )
}

export function onExpiryPrompts(
  callback: (prompts: ExpiryPrompt[]) => void,
): Promise<UnlistenFn> {
  return listen<ExpiryPrompt[]>("expiry-prompts-changed", (event) => {
    callback(event.payload)
  })
}

export function onWorkspaceStatus(
  callback: (status: WorkspaceStatus) => void,
): Promise<UnlistenFn> {
  return listen<WorkspaceStatus>(EVENT_NAMES.WORKSPACE_STATUS, (event) => {
    callback(event.payload)
  })
}

export function onUpdateStatus(
  callback: (status: UpdateStatus) => void,
): Promise<UnlistenFn> {
  return listen<UpdateStatus>(EVENT_NAMES.UPDATE_STATUS, (event) => {
    callback(event.payload)
  })
}

export function onAppSettingsChanged(
  callback: (state: import("$shared/app-settings.js").AppSettingsState) => void,
): Promise<UnlistenFn> {
  return listen<import("$shared/app-settings.js").AppSettingsState>(
    EVENT_NAMES.APP_SETTINGS_CHANGED,
    (event) => {
      callback(event.payload)
    },
  )
}

export async function onAgentTasksChanged(
  callback: (list: AgentTaskList) => void,
): Promise<UnlistenFn> {
  return listen<AgentTaskList>("agent-tasks-changed", (event) =>
    callback(event.payload),
  )
}
