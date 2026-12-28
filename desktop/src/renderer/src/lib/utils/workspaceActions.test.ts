import { describe, expect, it } from "vitest"
import type { Workspace } from "$lib/types/index.js"
import { availableActions } from "./workspaceActions.js"

function workspace(status?: string, ide?: string): Workspace {
  return {
    id: "demo",
    status,
    ide: ide ? { name: ide } : undefined,
  } as Workspace
}

describe("availableActions", () => {
  it("offers editor, terminal and stop for a running workspace", () => {
    expect(availableActions(workspace("Running", "vscode"))).toEqual({
      start: false,
      stop: true,
      editor: true,
      terminal: true,
    })
  })

  it("hides the editor when no editor is configured", () => {
    expect(availableActions(workspace("Running", "none")).editor).toBe(false)
    expect(availableActions(workspace("Running")).editor).toBe(false)
  })

  it.each([undefined, "Stopped", "NotFound", "Failed"])(
    "offers only start when the status is %s",
    (status) => {
      expect(availableActions(workspace(status, "vscode"))).toEqual({
        start: true,
        stop: false,
        editor: false,
        terminal: false,
      })
    },
  )

  it("keeps stop available while a start can be interrupted", () => {
    const can = availableActions(workspace("Stopped", "vscode"), {
      state: "running",
      activity: "starting",
    } as Parameters<typeof availableActions>[1])
    expect(can).toEqual({
      start: false,
      stop: true,
      editor: false,
      terminal: false,
    })
  })
})
