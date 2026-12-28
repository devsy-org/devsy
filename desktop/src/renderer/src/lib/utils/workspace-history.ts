import type { Workspace } from "$lib/types/index.js"
import type { WorkspaceSourceType } from "$lib/utils/workspace-source.js"

const HISTORY_KEY = "devsy-workspace-launch-history"
const MAX_STORED_SOURCES = 30
const MAX_SHOWN_SOURCES = 4

export interface RecentSource {
  type: WorkspaceSourceType
  value: string
  at: number
}

export interface LaunchHistory {
  sources: RecentSource[]
  ide: string
  agents: string[]
}

export function loadLaunchHistory(): LaunchHistory {
  const empty: LaunchHistory = { sources: [], ide: "none", agents: [] }
  try {
    const stored = JSON.parse(localStorage.getItem(HISTORY_KEY) ?? "null")
    if (!stored) return empty
    return {
      sources: Array.isArray(stored.sources) ? stored.sources : [],
      ide: typeof stored.ide === "string" ? stored.ide : "none",
      agents: Array.isArray(stored.agents) ? stored.agents : [],
    }
  } catch {
    return empty
  }
}

function hasCredentials(value: string): boolean {
  return /^[a-z][a-z0-9+.-]*:\/\/[^/@]*:[^/@]*@/i.test(value)
}

export function recordLaunch(launch: {
  type: WorkspaceSourceType
  value: string
  ide: string
  agents: string[]
}): void {
  const previous = loadLaunchHistory().sources
  const value = launch.value.trim()
  const sources =
    !value || hasCredentials(value)
      ? previous
      : [
          { type: launch.type, value, at: Date.now() },
          ...previous.filter(
            (source) => source.type !== launch.type || source.value !== value,
          ),
        ].slice(0, MAX_STORED_SOURCES)
  try {
    localStorage.setItem(
      HISTORY_KEY,
      JSON.stringify({ sources, ide: launch.ide, agents: launch.agents }),
    )
  } catch {
    return
  }
}

function sourceValue(
  workspace: Workspace,
  type: WorkspaceSourceType,
): string | undefined {
  if (type === "git") return workspace.source?.gitRepository
  if (type === "local") return workspace.source?.localFolder
  return workspace.source?.image
}

function sourceKey(type: WorkspaceSourceType, value: string): string {
  if (type !== "git") return value
  return value
    .replace(/^https?:\/\//i, "")
    .replace(/\/+$/, "")
    .replace(/\.git$/i, "")
    .toLowerCase()
}

export function recentSources(
  type: WorkspaceSourceType,
  workspaces: Workspace[],
  history: LaunchHistory,
): string[] {
  const candidates = [
    ...history.sources.filter((source) => source.type === type),
    ...workspaces.flatMap((workspace) => {
      const value = sourceValue(workspace, type)
      if (!value || hasCredentials(value)) return []
      const at = Date.parse(
        workspace.lastUsed ?? workspace.creationTimestamp ?? "",
      )
      return [{ type, value, at: Number.isNaN(at) ? 0 : at }]
    }),
  ].sort((a, b) => b.at - a.at)

  const seen = new Set<string>()
  const values: string[] = []
  for (const { value } of candidates) {
    const key = sourceKey(type, value)
    if (seen.has(key)) continue
    seen.add(key)
    values.push(value)
    if (values.length === MAX_SHOWN_SOURCES) break
  }
  return values
}

export function recentSourceLabel(
  type: WorkspaceSourceType,
  value: string,
): string {
  if (type !== "git") return value
  return value
    .replace(/^https?:\/\//i, "")
    .replace(/\/+$/, "")
    .replace(/\.git$/i, "")
}

export function lastUsedProvider(
  workspaces: Workspace[],
  available: string[],
): string {
  const used = workspaces
    .filter((workspace) => available.includes(workspace.provider?.name ?? ""))
    .sort(
      (a, b) =>
        (Date.parse(b.lastUsed ?? "") || 0) -
        (Date.parse(a.lastUsed ?? "") || 0),
    )
  return used[0]?.provider?.name ?? ""
}
