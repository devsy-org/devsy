import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import type { GatewayWorkerState } from "$shared/gateway.js"
import { gatewayError, status } from "./test-support.js"

const gw = vi.hoisted(() => ({
  gatewayStatus: vi.fn(),
  gatewayConfigure: vi.fn(),
  gatewayStart: vi.fn(),
  gatewayStop: vi.fn(),
}))

vi.mock("$lib/ipc/gateway.js", () => ({
  gatewayStatus: (...args: unknown[]) => gw.gatewayStatus(...args),
  gatewayConfigure: (...args: unknown[]) => gw.gatewayConfigure(...args),
  gatewayStart: (...args: unknown[]) => gw.gatewayStart(...args),
  gatewayStop: (...args: unknown[]) => gw.gatewayStop(...args),
}))

import RemoteAccessSettings from "./RemoteAccessSettings.svelte"

function field(label: string): HTMLInputElement {
  return screen.getByLabelText(label) as HTMLInputElement
}

async function typeInto(label: string, value: string) {
  await fireEvent.input(field(label), { target: { value } })
}

describe("RemoteAccessSettings", () => {
  beforeEach(() => {
    vi.clearAllMocks()
    gw.gatewayStatus.mockResolvedValue(status("disabled"))
  })
  afterEach(cleanup)

  it("is disabled by default and does not claim anything is listening", async () => {
    render(RemoteAccessSettings)
    expect(
      (await screen.findByTestId("gateway-worker-state")).textContent,
    ).toBe("Disabled")
    expect(
      screen.getByText("Remote access is off. Nothing is listening."),
    ).toBeTruthy()
    expect(screen.queryByText(/enabled/i)).toBeNull()
    expect(
      (screen.getByRole("button", { name: "Stop" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true)
  })

  it.each<[GatewayWorkerState, string]>([
    ["starting", "Starting"],
    ["listening", "Listening"],
    ["bind-failed", "Bind failed"],
    ["stopped", "Stopped"],
    ["unreachable", "Unreachable"],
  ])("shows the real worker state %s", async (state, label) => {
    // Saved config says enabled in every case. Only the worker decides the badge.
    gw.gatewayStatus.mockResolvedValue(status(state))
    render(RemoteAccessSettings)
    await waitFor(() =>
      expect(screen.getByTestId("gateway-worker-state").textContent).toBe(
        label,
      ),
    )
  })

  it("shows the worker error on bind failure", async () => {
    gw.gatewayStatus.mockResolvedValue(
      status(
        "bind-failed",
        {},
        { error: "listen tcp 192.168.1.20:22022: address already in use" },
      ),
    )
    render(RemoteAccessSettings)
    expect(
      (await screen.findByTestId("gateway-worker-error")).textContent,
    ).toContain("address already in use")
  })

  it("says loopback means this machine only", async () => {
    gw.gatewayStatus.mockResolvedValue(
      status("listening", {}, { listenAddress: "127.0.0.1:22022" }),
    )
    render(RemoteAccessSettings)
    expect(
      (await screen.findByTestId("gateway-loopback-note")).textContent,
    ).toContain("this machine only")
  })

  it("does not show the loopback note for a remote address", async () => {
    gw.gatewayStatus.mockResolvedValue(
      status("listening", {}, { listenAddress: "192.168.1.20:22022" }),
    )
    render(RemoteAccessSettings)
    await screen.findByText(/Clients connect to/)
    expect(screen.queryByTestId("gateway-loopback-note")).toBeNull()
  })

  it("shows the host key fingerprint when present", async () => {
    gw.gatewayStatus.mockResolvedValue(
      status("listening", { hostKeyFingerprint: "SHA256:hostkey" }),
    )
    render(RemoteAccessSettings)
    expect(
      (await screen.findByTestId("gateway-host-fingerprint")).textContent,
    ).toBe("SHA256:hostkey")
  })

  it("shows the port rules as a hint and blocks port 2222 and out-of-range ports", async () => {
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    expect(document.body.textContent).toContain("1024-65535, not 2222")
    const save = screen.getByRole("button", {
      name: "Save",
    }) as HTMLButtonElement
    await typeInto("Listener address", "10.0.0.5:2222")
    expect(save.disabled).toBe(true)
    expect(screen.getByTestId("gateway-listen-invalid").textContent).toContain(
      "2222",
    )
    await typeInto("Listener address", "10.0.0.5:80")
    expect(save.disabled).toBe(true)
    await typeInto("Listener address", "10.0.0.5:22023")
    expect(save.disabled).toBe(false)
  })

  it("saves only on the explicit Save button", async () => {
    gw.gatewayConfigure.mockResolvedValue(
      status("disabled").gateway && {
        ...(status("disabled").gateway as object),
        listenAddress: "10.0.0.5:22023",
      },
    )
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    await typeInto("Listener address", "10.0.0.5:22023")
    expect(gw.gatewayConfigure).not.toHaveBeenCalled()
    await fireEvent.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() =>
      expect(gw.gatewayConfigure).toHaveBeenCalledWith({
        listen: "10.0.0.5:22023",
      }),
    )
  })

  it("keeps an edit typed while a save is running", async () => {
    let finish: (v: unknown) => void = () => {}
    gw.gatewayConfigure.mockImplementation(
      () => new Promise((resolve) => (finish = resolve)),
    )
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    await typeInto("Advertised host", "first.example.net")
    await fireEvent.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(gw.gatewayConfigure).toHaveBeenCalled())
    await typeInto("Advertised host", "second.example.net")
    finish({
      ...(status("disabled").gateway as object),
      advertisedHost: "first.example.net",
    })
    await waitFor(() =>
      expect(gw.gatewayStatus.mock.calls.length).toBeGreaterThan(0),
    )
    await waitFor(() =>
      expect(field("Advertised host").value).toBe("second.example.net"),
    )
  })

  it("keeps pending values and shows the error when Save fails", async () => {
    gw.gatewayConfigure.mockRejectedValue(
      gatewayError("listen tcp 10.0.0.5:22023: bind: address already in use"),
    )
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    await typeInto("Listener address", "10.0.0.5:22023")
    await typeInto("Advertised host", "box.example.net")
    await fireEvent.click(screen.getByRole("button", { name: "Save" }))
    const alert = await screen.findByTestId("gateway-save-error")
    expect(alert.textContent).toContain("address already in use")
    expect(field("Listener address").value).toBe("10.0.0.5:22023")
    expect(field("Advertised host").value).toBe("box.example.net")
    expect(
      (screen.getByRole("button", { name: "Save" }) as HTMLButtonElement)
        .disabled,
    ).toBe(false)
  })

  it("warns that an endpoint change can interrupt a listening worker", async () => {
    gw.gatewayStatus.mockResolvedValue(status("listening"))
    render(RemoteAccessSettings)
    await screen.findByText(/Clients connect to/)
    expect(screen.queryByTestId("gateway-interrupt-warning")).toBeNull()
    await typeInto("Listener address", "0.0.0.0:22022")
    expect(
      screen.getByTestId("gateway-interrupt-warning").textContent,
    ).toContain("interrupt acceptance and disconnect active sessions")
  })

  it("does not overwrite pending edits when the worker state refreshes", async () => {
    gw.gatewayStart.mockResolvedValue({
      state: "listening",
      appliedGeneration: 1,
    })
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    await typeInto("Advertised host", "pending.example.net")
    gw.gatewayStatus.mockResolvedValue(status("listening"))
    await fireEvent.click(screen.getByRole("button", { name: "Start" }))
    await waitFor(() =>
      expect(screen.getByTestId("gateway-worker-state").textContent).toBe(
        "Listening",
      ),
    )
    expect(field("Advertised host").value).toBe("pending.example.net")
  })

  it("calls start and stop from the buttons", async () => {
    gw.gatewayStart.mockResolvedValue({
      state: "starting",
      appliedGeneration: 1,
    })
    gw.gatewayStop.mockResolvedValue(undefined)
    render(RemoteAccessSettings)
    await screen.findByTestId("gateway-worker-state")
    gw.gatewayStatus.mockResolvedValue(status("listening"))
    await fireEvent.click(screen.getByRole("button", { name: "Start" }))
    await waitFor(() => expect(gw.gatewayStart).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(
        (screen.getByRole("button", { name: "Stop" }) as HTMLButtonElement)
          .disabled,
      ).toBe(false),
    )
    await fireEvent.click(screen.getByRole("button", { name: "Stop" }))
    await waitFor(() => expect(gw.gatewayStop).toHaveBeenCalledTimes(1))
  })

  it("unmounting aborts only its reader and never stops the worker", async () => {
    let signal: AbortSignal | undefined
    gw.gatewayStatus.mockImplementation((s: AbortSignal) => {
      signal = s
      return new Promise(() => {})
    })
    const view = render(RemoteAccessSettings)
    await waitFor(() => expect(signal).toBeDefined())
    expect(signal?.aborted).toBe(false)
    view.unmount()
    expect(signal?.aborted).toBe(true)
    expect(gw.gatewayStop).not.toHaveBeenCalled()
    expect(gw.gatewayStart).not.toHaveBeenCalled()
    expect(gw.gatewayConfigure).not.toHaveBeenCalled()
  })
})
