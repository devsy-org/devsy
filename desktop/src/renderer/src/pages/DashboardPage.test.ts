import { cleanup, render, screen } from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

vi.mock("$lib/router.js", () => ({ goto: vi.fn() }))
vi.mock("$lib/ipc/commands.js", () => ({ workspaceStop: vi.fn() }))

import { machinesLoading } from "$lib/stores/machines.js"
import { providers, providersLoading } from "$lib/stores/providers.js"
import { workspacesLoading } from "$lib/stores/workspaces.js"
import DashboardPage from "./DashboardPage.svelte"

function show(list: Parameters<typeof providers.set>[0]) {
  providers.set(list)
  providersLoading.set(false)
  workspacesLoading.set(false)
  machinesLoading.set(false)
  render(DashboardPage)
}

afterEach(cleanup)

describe("DashboardPage first run", () => {
  it("asks for a provider when there are none", () => {
    show([])
    expect(screen.getByText("Add a provider to get started")).toBeTruthy()
    expect(screen.queryByRole("button", { name: "New Workspace" })).toBeNull()
  })

  it("asks to finish setup when no provider is initialized", () => {
    show([{ name: "docker", state: { initialized: false } }])
    expect(screen.getByText("Finish setting up a provider")).toBeTruthy()
    expect(screen.getByRole("button", { name: "Open Providers" })).toBeTruthy()
  })

  it("offers a new workspace once a provider is ready", () => {
    show([{ name: "docker", state: { initialized: true } }])
    expect(screen.getByRole("button", { name: "New Workspace" })).toBeTruthy()
  })
})
