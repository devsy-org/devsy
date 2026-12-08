import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/svelte"
import { tick } from "svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import type { GatewayConnection } from "$shared/gateway.js"
import { gatewayError, grant, list, status } from "./test-support.js"

const gw = vi.hoisted(() => ({
  gatewayStatus: vi.fn(),
  gatewayList: vi.fn(),
  gatewaySessions: vi.fn(),
  gatewayStop: vi.fn(),
  gatewayStart: vi.fn(),
  gatewayConfigure: vi.fn(),
  gatewayGrant: vi.fn(),
  gatewaySetWorkspaceAccess: vi.fn(),
  gatewayRevoke: vi.fn(),
  gatewayConfig: vi.fn(),
  gatewayDisconnect: vi.fn(),
  gatewayPickPublicKey: vi.fn(),
}))

vi.mock("$lib/ipc/gateway.js", () => ({
  gatewayStatus: (...a: unknown[]) => gw.gatewayStatus(...a),
  gatewayList: (...a: unknown[]) => gw.gatewayList(...a),
  gatewaySessions: (...a: unknown[]) => gw.gatewaySessions(...a),
  gatewayStop: (...a: unknown[]) => gw.gatewayStop(...a),
  gatewayStart: (...a: unknown[]) => gw.gatewayStart(...a),
  gatewayConfigure: (...a: unknown[]) => gw.gatewayConfigure(...a),
  gatewayGrant: (...a: unknown[]) => gw.gatewayGrant(...a),
  gatewaySetWorkspaceAccess: (...a: unknown[]) =>
    gw.gatewaySetWorkspaceAccess(...a),
  gatewayRevoke: (...a: unknown[]) => gw.gatewayRevoke(...a),
  gatewayConfig: (...a: unknown[]) => gw.gatewayConfig(...a),
  gatewayDisconnect: (...a: unknown[]) => gw.gatewayDisconnect(...a),
  gatewayPickPublicKey: (...a: unknown[]) => gw.gatewayPickPublicKey(...a),
}))

import ExposeRemotely from "./ExposeRemotely.svelte"

const props = { workspaceId: "api", context: "default", uid: "u1" }

function connection(
  overrides: Partial<GatewayConnection> = {},
): GatewayConnection {
  return {
    id: "c1",
    grantId: grant().id,
    context: "default",
    workspaceUid: "u1",
    fingerprint: "SHA256:abc123",
    remoteAddress: "203.0.113.9:50000",
    startedAt: "2026-01-01T00:00:00Z",
    phase: "connected",
    ...overrides,
  }
}

function toggle(): HTMLElement {
  return screen.getByRole("switch", { name: "Expose remotely" })
}

async function loaded() {
  await waitFor(() => expect(screen.queryByText("Loading...")).toBeNull())
}

function load(opts: {
  configured?: boolean
  grants?: ReturnType<typeof grant>[]
  enabled?: boolean
  sessions?: GatewayConnection[]
}) {
  gw.gatewayStatus.mockResolvedValue(
    opts.configured === false ? status("disabled") : status("listening"),
  )
  gw.gatewayList.mockResolvedValue(
    list(opts.grants ?? [], opts.enabled ?? false),
  )
  gw.gatewaySessions.mockResolvedValue(opts.sessions ?? [])
}

describe("ExposeRemotely", () => {
  beforeEach(() => {
    vi.clearAllMocks()
    load({})
  })
  afterEach(cleanup)

  it("starts off, disabled, with the reason when no listener is configured", async () => {
    load({ configured: false })
    render(ExposeRemotely, { props })
    await loaded()
    expect(toggle().getAttribute("aria-checked")).toBe("false")
    expect(toggle().hasAttribute("disabled")).toBe(true)
    expect(screen.getByTestId("expose-block-reason").textContent).toContain(
      "Set a listener address",
    )
  })

  it("stays off and disabled until at least one valid grant exists", async () => {
    load({ grants: [grant({ state: "revoked" })] })
    render(ExposeRemotely, { props })
    await loaded()
    expect(toggle().hasAttribute("disabled")).toBe(true)
    expect(screen.getByTestId("expose-block-reason").textContent).toContain(
      "Add a key grant first",
    )
  })

  it("turns on with a listener and a valid grant, using the workspace identity", async () => {
    load({ grants: [grant()] })
    gw.gatewaySetWorkspaceAccess.mockResolvedValue({
      context: "default",
      workspaceUid: "u1",
      enabled: true,
    })
    render(ExposeRemotely, { props })
    await loaded()
    expect(toggle().hasAttribute("disabled")).toBe(false)
    await fireEvent.click(toggle())
    await waitFor(() =>
      expect(gw.gatewaySetWorkspaceAccess).toHaveBeenCalledWith({
        workspaceId: "api",
        context: "default",
        expectedUid: "u1",
        enabled: true,
      }),
    )
  })

  it("turns off and says active access is closed", async () => {
    load({ grants: [grant()], enabled: true })
    gw.gatewaySetWorkspaceAccess.mockResolvedValue({
      context: "default",
      workspaceUid: "u1",
      enabled: false,
    })
    render(ExposeRemotely, { props })
    await loaded()
    await waitFor(() =>
      expect(toggle().getAttribute("aria-checked")).toBe("true"),
    )
    expect(document.body.textContent).toContain("closes active access")
    load({ grants: [grant()], enabled: false })
    await fireEvent.click(toggle())
    await waitFor(() =>
      expect(gw.gatewaySetWorkspaceAccess).toHaveBeenCalledWith(
        expect.objectContaining({ enabled: false }),
      ),
    )
    await screen.findByText(/Active access was closed/)
    expect(gw.gatewayStop).not.toHaveBeenCalled()
  })

  it("sends Off right after On while the refresh is still pending", async () => {
    load({ grants: [grant()] })
    gw.gatewaySetWorkspaceAccess.mockImplementation(
      async (req: { enabled: boolean }) => ({
        context: "default",
        workspaceUid: "u1",
        enabled: req.enabled,
      }),
    )
    render(ExposeRemotely, { props })
    await loaded()
    // The refresh that follows the change never answers, so the snapshot stays
    // at its pre-change value.
    gw.gatewayList.mockImplementation(() => new Promise(() => {}))
    await fireEvent.click(toggle())
    await screen.findByText(/Remote access to this workspace is on/)
    await waitFor(() => expect(toggle().hasAttribute("disabled")).toBe(false))
    await fireEvent.click(toggle())
    await waitFor(() =>
      expect(gw.gatewaySetWorkspaceAccess).toHaveBeenLastCalledWith(
        expect.objectContaining({ enabled: false }),
      ),
    )
    expect(gw.gatewaySetWorkspaceAccess).toHaveBeenCalledTimes(2)
  })

  it("shows the fixed non-root user, fingerprint and state of each grant", async () => {
    load({ grants: [grant({ state: "workspace-disabled" })] })
    render(ExposeRemotely, { props })
    await loaded()
    const row = screen.getByTestId("gateway-grant")
    expect(row.textContent).toContain("workstation")
    expect(row.textContent).toContain("dev")
    expect(row.textContent).toContain("uid 1000")
    expect(row.textContent).toContain("SHA256:abc123")
    expect(screen.getByTestId("gateway-grant-state").textContent).toBe(
      "Waiting for this workspace to be exposed",
    )
  })

  it("does not render other workspaces' grants or connections", async () => {
    load({
      grants: [
        grant(),
        grant({ id: "g-other-ctx", label: "other-context", context: "work" }),
        grant({ id: "g-other-uid", label: "other-uid", workspaceUid: "u2" }),
      ],
      sessions: [
        connection(),
        connection({
          id: "c2",
          grantId: "g-other-ctx",
          context: "work",
          remoteAddress: "198.51.100.1:1",
        }),
        connection({
          id: "c3",
          workspaceUid: "u2",
          remoteAddress: "198.51.100.2:2",
        }),
      ],
    })
    render(ExposeRemotely, { props })
    await loaded()
    expect(screen.getAllByTestId("gateway-grant")).toHaveLength(1)
    expect(screen.getAllByTestId("gateway-connection")).toHaveLength(1)
    expect(document.body.textContent).not.toContain("other-context")
    expect(document.body.textContent).not.toContain("other-uid")
    expect(document.body.textContent).not.toContain("198.51.100")
  })

  describe("adding a key", () => {
    async function open() {
      render(ExposeRemotely, { props })
      await loaded()
    }

    it("sends the key text with the workspace identity and clears the field after success", async () => {
      gw.gatewayGrant.mockResolvedValue(grant({ label: "laptop" }))
      await open()
      await fireEvent.input(screen.getByLabelText("Key name"), {
        target: { value: "laptop" },
      })
      await fireEvent.input(screen.getByLabelText("Public key"), {
        target: { value: "ssh-ed25519 AAAAC3 laptop" },
      })
      await fireEvent.click(
        screen.getByRole("button", { name: "Add key access" }),
      )
      await waitFor(() =>
        expect(gw.gatewayGrant).toHaveBeenCalledWith({
          workspaceId: "api",
          context: "default",
          expectedUid: "u1",
          label: "laptop",
          key: { kind: "text", text: "ssh-ed25519 AAAAC3 laptop" },
          user: undefined,
        }),
      )
      await waitFor(() =>
        expect(
          (screen.getByLabelText("Public key") as HTMLTextAreaElement).value,
        ).toBe(""),
      )
    })

    it("locks the fields while a grant is pending so edits are not lost", async () => {
      let finish: (g: ReturnType<typeof grant>) => void = () => {}
      gw.gatewayGrant.mockReturnValue(
        new Promise((resolve) => {
          finish = resolve
        }),
      )
      await open()
      await fireEvent.input(screen.getByLabelText("Key name"), {
        target: { value: "laptop" },
      })
      await fireEvent.input(screen.getByLabelText("Public key"), {
        target: { value: "ssh-ed25519 AAAAC3 laptop" },
      })
      await fireEvent.click(
        screen.getByRole("button", { name: "Add key access" }),
      )
      await waitFor(() =>
        expect(
          (screen.getByLabelText("Key name") as HTMLInputElement).disabled,
        ).toBe(true),
      )
      expect(
        (screen.getByLabelText("Public key") as HTMLTextAreaElement).disabled,
      ).toBe(true)
      expect(
        (screen.getByLabelText("Container user") as HTMLInputElement).disabled,
      ).toBe(true)
      finish(grant({ label: "laptop" }))
      await waitFor(() =>
        expect(
          (screen.getByLabelText("Key name") as HTMLInputElement).disabled,
        ).toBe(false),
      )
    })

    it.each(["root", "ROOT", "0"])(
      "refuses the container user %s",
      async (user) => {
        await open()
        await fireEvent.input(screen.getByLabelText("Key name"), {
          target: { value: "k" },
        })
        await fireEvent.input(screen.getByLabelText("Public key"), {
          target: { value: "ssh-ed25519 AAAA k" },
        })
        await fireEvent.input(screen.getByLabelText("Container user"), {
          target: { value: user },
        })
        expect(
          screen.getByTestId("gateway-user-invalid").textContent,
        ).toContain("non-root")
        const submit = screen.getByRole("button", {
          name: "Add key access",
        }) as HTMLButtonElement
        expect(submit.disabled).toBe(true)
        expect(gw.gatewayGrant).not.toHaveBeenCalled()
      },
    )

    it("shows a grant-specific CLI error inline and keeps the pending values", async () => {
      gw.gatewayGrant.mockRejectedValue(
        gatewayError('user "ghost" does not exist in the container', true),
      )
      await open()
      await fireEvent.input(screen.getByLabelText("Key name"), {
        target: { value: "laptop" },
      })
      await fireEvent.input(screen.getByLabelText("Public key"), {
        target: { value: "ssh-ed25519 AAAA laptop" },
      })
      await fireEvent.input(screen.getByLabelText("Container user"), {
        target: { value: "ghost" },
      })
      await fireEvent.click(
        screen.getByRole("button", { name: "Add key access" }),
      )
      const inline = await screen.findByTestId("gateway-grant-error")
      expect(inline.textContent).toContain('user "ghost" does not exist')
      expect(
        (screen.getByLabelText("Key name") as HTMLInputElement).value,
      ).toBe("laptop")
      expect(
        (screen.getByLabelText("Public key") as HTMLTextAreaElement).value,
      ).toBe("ssh-ed25519 AAAA laptop")
      expect(
        (screen.getByLabelText("Container user") as HTMLInputElement).value,
      ).toBe("ghost")
    })

    it("does not send pasted private key material", async () => {
      await open()
      await fireEvent.input(screen.getByLabelText("Key name"), {
        target: { value: "k" },
      })
      await fireEvent.input(screen.getByLabelText("Public key"), {
        target: {
          value:
            "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----",
        },
      })
      expect(screen.getByText(/looks like a private key/)).toBeTruthy()
      const submit = screen.getByRole("button", {
        name: "Add key access",
      }) as HTMLButtonElement
      expect(submit.disabled).toBe(true)
      await fireEvent.submit(submit.closest("form") as HTMLFormElement)
      expect(gw.gatewayGrant).not.toHaveBeenCalled()
    })

    it("uses the picker result as a token and file name only", async () => {
      gw.gatewayPickPublicKey.mockResolvedValue({
        pickToken: "tok-1",
        fileName: "id_ed25519.pub",
      })
      gw.gatewayGrant.mockResolvedValue(grant())
      await open()
      await fireEvent.input(screen.getByLabelText("Key name"), {
        target: { value: "laptop" },
      })
      await fireEvent.click(
        screen.getByRole("button", { name: "Choose key file" }),
      )
      await screen.findByText("id_ed25519.pub")
      await fireEvent.click(
        screen.getByRole("button", { name: "Add key access" }),
      )
      await waitFor(() =>
        expect(gw.gatewayGrant).toHaveBeenCalledWith(
          expect.objectContaining({
            key: { kind: "file", pickToken: "tok-1" },
          }),
        ),
      )
    })
  })

  describe("revoking a key", () => {
    it("asks first, then revokes only that grant", async () => {
      load({ grants: [grant()] })
      gw.gatewayRevoke.mockResolvedValue(undefined)
      render(ExposeRemotely, { props })
      await loaded()
      await fireEvent.click(
        screen.getByRole("button", {
          name: /Revoke key access for workstation/,
        }),
      )
      const dialog = await screen.findByRole("dialog")
      expect(dialog.textContent).toContain("keep running")
      expect(gw.gatewayRevoke).not.toHaveBeenCalled()
      await fireEvent.click(
        within(dialog).getByRole("button", { name: "Revoke" }),
      )
      await waitFor(() =>
        expect(gw.gatewayRevoke).toHaveBeenCalledWith({ grantId: grant().id }),
      )
    })

    it("does not revoke when the dialog is cancelled", async () => {
      load({ grants: [grant()] })
      render(ExposeRemotely, { props })
      await loaded()
      await fireEvent.click(
        screen.getByRole("button", {
          name: /Revoke key access for workstation/,
        }),
      )
      const dialog = await screen.findByRole("dialog")
      await fireEvent.click(
        within(dialog).getByRole("button", { name: "Cancel" }),
      )
      expect(gw.gatewayRevoke).not.toHaveBeenCalled()
    })

    it("offers no revoke button for an already revoked grant", async () => {
      load({ grants: [grant({ state: "revoked" })] })
      render(ExposeRemotely, { props })
      await loaded()
      expect(
        screen.queryByRole("button", { name: /Revoke key access/ }),
      ).toBeNull()
      expect(screen.getByTestId("gateway-grant-state").textContent).toBe(
        "Revoked",
      )
    })
  })

  it("shows a copyable SSH config with the known hosts line, fingerprint and start note", async () => {
    load({ grants: [grant()] })
    gw.gatewayConfig.mockResolvedValue({
      grantId: grant().id,
      host: "devbox.example.net",
      port: "22022",
      user: grant().id,
      hostKeyAlias: "devsy-gateway-gw1",
      hostKeyLine: "ssh-ed25519 AAAAHOST",
      hostKeyFingerprint: "SHA256:hostfp",
      clientKeyFingerprint: "SHA256:clientfp",
      sshConfig: "Host api\n  HostName devbox.example.net\n  Port 22022",
      knownHostsLine: "[devbox.example.net]:22022 ssh-ed25519 AAAAHOST",
    })
    render(ExposeRemotely, { props })
    await loaded()
    await fireEvent.click(
      screen.getByRole("button", { name: /Show SSH config for workstation/ }),
    )
    expect(
      (await screen.findByTestId("gateway-ssh-config")).textContent,
    ).toContain("Port 22022")
    expect(screen.getByTestId("gateway-known-hosts").textContent).toContain(
      "ssh-ed25519 AAAAHOST",
    )
    const panel = screen.getByTestId("gateway-client-config")
    expect(panel.textContent).toContain("SHA256:hostfp")
    expect(panel.textContent).toContain(
      "starts this workspace's existing container if it is stopped",
    )
    expect(screen.getByRole("button", { name: "Copy SSH config" })).toBeTruthy()
    expect(gw.gatewayConfig).toHaveBeenCalledWith({ grantId: grant().id })
  })

  it("lists live connections and disconnects one", async () => {
    load({ grants: [grant()], sessions: [connection()] })
    gw.gatewayDisconnect.mockResolvedValue(undefined)
    render(ExposeRemotely, { props })
    await loaded()
    expect(document.body.textContent).toContain(
      "Processes already started in the container keep running",
    )
    await fireEvent.click(
      screen.getByRole("button", { name: /Disconnect 203.0.113.9:50000/ }),
    )
    await waitFor(() =>
      expect(gw.gatewayDisconnect).toHaveBeenCalledWith({ connectionId: "c1" }),
    )
    expect(gw.gatewayRevoke).not.toHaveBeenCalled()
  })

  it("does not show another workspace's access notice after switching", async () => {
    load({ grants: [grant()], enabled: true })
    let finish: (v: unknown) => void = () => {}
    gw.gatewaySetWorkspaceAccess.mockImplementation(
      () => new Promise((resolve) => (finish = resolve)),
    )
    const view = render(ExposeRemotely, { props })
    await loaded()
    await fireEvent.click(toggle())
    await waitFor(() => expect(gw.gatewaySetWorkspaceAccess).toHaveBeenCalled())
    await view.rerender({ workspaceId: "web", context: "work", uid: "u9" })
    finish({ context: "default", workspaceUid: "u1", enabled: false })
    await loaded()
    await tick()
    await tick()
    expect(
      screen.queryByText(/Remote access to this workspace is off/),
    ).toBeNull()
  })

  describe("switch after moving to another workspace mid-request", () => {
    const other = { workspaceId: "web", context: "work", uid: "u9" }

    async function startOnThenMove(): Promise<{
      resolve: (v: unknown) => void
      reject: (e: Error) => void
    }> {
      const grants = [
        grant(),
        grant({ id: "g-b", context: "work", workspaceUid: "u9" }),
      ]
      load({ grants })
      let pending = { resolve: (_v: unknown) => {}, reject: (_e: Error) => {} }
      gw.gatewaySetWorkspaceAccess.mockImplementation(
        () =>
          new Promise((resolve, reject) => {
            pending = { resolve, reject }
          }),
      )
      const view = render(ExposeRemotely, { props })
      await loaded()
      await fireEvent.click(toggle())
      await waitFor(() =>
        expect(gw.gatewaySetWorkspaceAccess).toHaveBeenCalledTimes(1),
      )
      await view.rerender(other)
      await loaded()
      await tick()
      return {
        resolve: (v) => pending.resolve(v),
        reject: (e) => pending.reject(e),
      }
    }

    it("shows the new workspace off when the old On request fails", async () => {
      const req = await startOnThenMove()
      req.reject(new Error("boom"))
      await tick()
      await tick()
      expect(toggle().getAttribute("aria-checked")).toBe("false")
    })

    it("shows the new workspace off when the old On request succeeds late", async () => {
      const req = await startOnThenMove()
      req.resolve({ context: "default", workspaceUid: "u1", enabled: true })
      await tick()
      await tick()
      expect(toggle().getAttribute("aria-checked")).toBe("false")
      expect(
        screen.queryByText(/Remote access to this workspace is on/),
      ).toBeNull()
    })
  })

  it("drops a stale result after the workspace or context changes", async () => {
    let resolveStale: (v: unknown) => void = () => {}
    const stale = new Promise((resolve) => {
      resolveStale = resolve
    })
    const otherGrant = grant({
      id: "g-new",
      label: "fresh-key",
      context: "work",
      workspaceUid: "u9",
    })
    gw.gatewayList.mockImplementationOnce(() => stale)
    gw.gatewayList.mockResolvedValue(list([otherGrant], false))
    const view = render(ExposeRemotely, { props })
    await waitFor(() => expect(gw.gatewayList).toHaveBeenCalledTimes(1))
    await view.rerender({ workspaceId: "web", context: "work", uid: "u9" })
    await screen.findByText("fresh-key")
    // The old reader answers late with a grant that would match the new workspace.
    resolveStale(
      list(
        [
          grant({
            id: "g-stale",
            label: "from-stale",
            context: "work",
            workspaceUid: "u9",
          }),
        ],
        true,
      ),
    )
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByText("from-stale")).toBeNull()
    expect(screen.getByText("fresh-key")).toBeTruthy()
  })

  it("shows grants without asking for sessions when no worker is listening", async () => {
    load({ grants: [grant()] })
    gw.gatewayStatus.mockResolvedValue(status("stopped"))
    gw.gatewaySessions.mockRejectedValue(
      new Error("the gateway is not running"),
    )
    render(ExposeRemotely, { props })
    await loaded()
    expect(screen.getAllByTestId("gateway-grant")).toHaveLength(1)
    expect(gw.gatewaySessions).not.toHaveBeenCalled()
    expect(screen.queryByText(/Could not refresh/)).toBeNull()
  })

  it("closing the view aborts its reader and never stops the worker or changes access", async () => {
    const signals: AbortSignal[] = []
    const hang = (s: AbortSignal) => {
      signals.push(s)
      return new Promise(() => {})
    }
    gw.gatewayStatus.mockImplementation(hang)
    gw.gatewayList.mockImplementation(hang)
    gw.gatewaySessions.mockImplementation(hang)
    const view = render(ExposeRemotely, { props })
    await waitFor(() => expect(signals).toHaveLength(2))
    expect(signals.every((s) => !s.aborted)).toBe(true)
    view.unmount()
    expect(signals.every((s) => s.aborted)).toBe(true)
    for (const fn of [
      gw.gatewayStop,
      gw.gatewayStart,
      gw.gatewayConfigure,
      gw.gatewaySetWorkspaceAccess,
      gw.gatewayRevoke,
      gw.gatewayDisconnect,
    ]) {
      expect(fn).not.toHaveBeenCalled()
    }
  })

  it("one view closing does not abort another view's reader", async () => {
    const signalsByView: AbortSignal[][] = [[], []]
    let current = 0
    gw.gatewayStatus.mockImplementation((s: AbortSignal) => {
      signalsByView[current].push(s)
      return new Promise(() => {})
    })
    gw.gatewayList.mockImplementation(() => new Promise(() => {}))
    gw.gatewaySessions.mockImplementation(() => new Promise(() => {}))
    const first = render(ExposeRemotely, { props })
    await waitFor(() => expect(signalsByView[0]).toHaveLength(1))
    current = 1
    const second = render(ExposeRemotely, {
      props: { ...props, workspaceId: "web", uid: "u2" },
    })
    await waitFor(() => expect(signalsByView[1]).toHaveLength(1))
    first.unmount()
    expect(signalsByView[0][0].aborted).toBe(true)
    expect(signalsByView[1][0].aborted).toBe(false)
    second.unmount()
  })

  it("shows a platform workspace as unsupported and does not poll", async () => {
    render(ExposeRemotely, { props: { ...props, platform: true } })
    expect(screen.getByText(/managed by a platform/)).toBeTruthy()
    expect(gw.gatewayStatus).not.toHaveBeenCalled()
  })
})
