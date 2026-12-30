// @vitest-environment node
import { describe, expect, it } from "vitest"
import { listWslWorkspaces } from "../wsl"

const distribution = process.env.DEVSY_WSL_TEST_DISTRO ?? ""

describe.runIf(distribution)("listWslWorkspaces against real WSL", () => {
  it("lists a workspace with its status", { timeout: 120_000 }, async () => {
    const snapshot = await listWslWorkspaces({ distribution, devsyPath: "" })
    expect(snapshot).toEqual({
      state: "ok",
      workspaces: [
        {
          id: "wsl-demo",
          label: "wsl-demo",
          source: "https://github.com/devsy-org/devsy",
          provider: "docker",
          lastUsed: "2026-12-28T12:00:00Z",
          status: "NotFound",
        },
      ],
    })
  })

  it("explains a CLI that is not there", { timeout: 60_000 }, async () => {
    const snapshot = await listWslWorkspaces({
      distribution,
      devsyPath: "/nope/devsy",
    })
    expect(snapshot).toMatchObject({ state: "error" })
    expect(JSON.stringify(snapshot)).toContain("not found in WSL")
  })

  it("reports an unknown distribution", { timeout: 60_000 }, async () => {
    const snapshot = await listWslWorkspaces({
      distribution: "devsy-missing",
      devsyPath: "",
    })
    expect(snapshot).toMatchObject({ state: "error" })
  })
})
