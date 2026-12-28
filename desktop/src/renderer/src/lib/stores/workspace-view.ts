import { writable } from "svelte/store"

export interface WorkspaceView {
  search: string
  sortBy: "recent" | "name"
  runningOnly: boolean
}

export const defaultWorkspaceView: WorkspaceView = {
  search: "",
  sortBy: "recent",
  runningOnly: false,
}

export const workspaceView = writable<WorkspaceView>(defaultWorkspaceView)
