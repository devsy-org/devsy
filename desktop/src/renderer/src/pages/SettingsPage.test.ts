import { render, screen } from "@testing-library/svelte"
import { afterEach, describe, expect, it, vi } from "vitest"

const route = vi.hoisted(() => ({ query: "" }))

vi.mock("$lib/router.js", () => ({
  querystring: {
    subscribe: (run: (value: string) => void) => {
      run(route.query)
      return () => {}
    },
  },
}))

function show(section = "", focus = "") {
  route.query = section ? `section=${section}` : ""
  if (focus) route.query += `&focus=${focus}`
  return render(SettingsPage)
}

vi.mock("$lib/components/update/UpdatesPanel.svelte", () => ({
  default: vi.fn(),
}))
vi.mock("$lib/ipc/gateway.js", () => ({
  gatewayStatus: vi.fn(async () => ({
    configured: false,
    worker: { state: "disabled", appliedGeneration: 0 },
  })),
  gatewayConfigure: vi.fn(),
  gatewayStart: vi.fn(),
  gatewayStop: vi.fn(),
}))

import SettingsPage from "./SettingsPage.svelte"

describe("SettingsPage layout", () => {
  afterEach(() => {
    document.body.innerHTML = ""
  })

  it("renders the startup toggles with the dependent open-to-tray switch disabled", async () => {
    show()

    const section = document.querySelector("#startup")
    if (!section) throw new Error("Startup section was not rendered")
    const switches = section.querySelectorAll('[role="switch"]')
    expect(switches).toHaveLength(2)
    const [runAtStartup, openToTray] = switches
    expect(runAtStartup.hasAttribute("disabled")).toBe(false)
    await vi.waitFor(() => {
      expect(openToTray.hasAttribute("disabled")).toBe(true)
    })
  })

  it("highlights the setting that search pointed at", () => {
    show("network", "setting-no-proxy")

    const marked = document.querySelectorAll("[data-setting-highlight]")
    expect(marked).toHaveLength(1)
    expect(marked[0].querySelector("#setting-no-proxy")).not.toBeNull()
  })

  it("renders the notification level select", () => {
    show("notifications")

    expect(screen.getByText("Workspace notifications")).toBeTruthy()
    expect(screen.getByText("Failures only")).toBeTruthy()
  })

  it.each([
    [
      "",
      [
        "General",
        "Workspaces and Git",
        "Keyboard shortcuts",
        "App",
        "In a terminal",
        "Startup",
      ],
    ],
    ["appearance", ["Appearance", "Theme", "UI scale"]],
    ["updates", ["Updates"]],
    ["network", ["Network and proxy", "Workspace addresses"]],
    ["diagnostics", ["Diagnostics"]],
    ["privacy", ["Privacy", "Secret security", "Usage data"]],
  ])("shows one group of settings for %s", (section, headings) => {
    show(section)

    expect(
      screen.getAllByRole("heading").map((heading) => heading.textContent),
    ).toEqual(headings)
  })

  it("renders Remote access as disabled until the worker reports otherwise", async () => {
    show("remote-access")

    expect(
      screen.getByRole("heading", { name: "Remote access", level: 1 }),
    ).toBeTruthy()
    const badge = await screen.findByTestId("gateway-worker-state")
    expect(badge.textContent).toBe("Disabled")
    expect(
      screen.getByText("Remote access is off. Nothing is listening."),
    ).toBeTruthy()
  })

  it("omits legacy Advanced controls that have no runtime consumers", () => {
    show()

    expect(screen.queryByRole("heading", { name: "Advanced" })).toBeNull()
    expect(document.querySelector("#advanced")).toBeNull()
    for (const label of [
      /experimental features may be unstable/i,
      /multiple devcontainer detection/i,
      /additional cli flags/i,
      /additional environment variables/i,
    ]) {
      expect(screen.queryByText(label)).toBeNull()
    }
  })
})
