import { describe, expect, it, vi } from "vitest"
import { createExpirySweep } from "../expiry-sweep.js"

const now = () => Date.parse("2030-01-01T12:00:00Z")

function sweepOf(expiresAt: string | undefined, prune = vi.fn()) {
  const sweep = createExpirySweep({
    workspaces: () => [{ expiresAt }],
    prune,
    onError: vi.fn(),
    now,
  })
  return { sweep, prune }
}

describe("expiry sweep", () => {
  it("prunes when a workspace has expired", async () => {
    const { sweep, prune } = sweepOf("2030-01-01T11:00:00Z")
    await sweep()
    expect(prune).toHaveBeenCalledOnce()
  })

  it("does nothing while nothing is due", async () => {
    for (const expiresAt of [undefined, "2030-01-01T13:00:00Z"]) {
      const { sweep, prune } = sweepOf(expiresAt)
      await sweep()
      expect(prune).not.toHaveBeenCalled()
    }
  })

  it("does not start a second prune while one runs", async () => {
    let finish = () => {}
    const prune = vi.fn(
      () => new Promise<void>((resolve) => (finish = resolve)),
    )
    const { sweep } = sweepOf("2030-01-01T11:00:00Z", prune)
    const first = sweep()
    await sweep()
    finish()
    await first
    expect(prune).toHaveBeenCalledOnce()
  })
})
