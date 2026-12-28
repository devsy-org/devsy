export interface WslWorkspace {
  id: string
  label: string
  source: string
  provider: string
  lastUsed?: string
  status?: string
}

export type WslSnapshot =
  | { state: "off" }
  | { state: "ok"; workspaces: WslWorkspace[] }
  | { state: "error"; message: string }
