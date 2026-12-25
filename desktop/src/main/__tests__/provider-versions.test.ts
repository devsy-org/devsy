// @vitest-environment node
import { describe, expect, it, vi } from "vitest"
import {
  checkProviderUpdates,
  listProviderVersions,
} from "../provider-versions.js"

function cliThrowing(code: string) {
  return {
    run: vi.fn(async () => {
      throw Object.assign(new Error("boom"), { cliError: { code } })
    }),
  }
}

describe("listProviderVersions", () => {
  it("recognizes an unsupported source by its error code", async () => {
    const cli = cliThrowing("provider_version_listing_unsupported")

    await expect(
      listProviderVersions(cli as never, "local", false),
    ).resolves.toEqual({ versions: [], unsupported: true })
  })

  it("reports other failures with their message", async () => {
    const cli = cliThrowing("UNKNOWN")

    await expect(
      listProviderVersions(cli as never, "docker", false),
    ).resolves.toEqual({ versions: [], unsupported: false, error: "boom" })
  })
})

describe("checkProviderUpdates", () => {
  it("compares the current version with the newest one", async () => {
    const cli = {
      run: vi.fn(async () => [
        { tag: "v2.0.0" },
        { tag: "v1.0.0", current: true },
      ]),
    }

    await expect(
      checkProviderUpdates(cli as never, [{ name: "docker" }]),
    ).resolves.toEqual({
      docker: {
        current: "v1.0.0",
        latest: "v2.0.0",
        updateAvailable: true,
        unsupported: false,
      },
    })
    expect(cli.run).toHaveBeenCalledWith([
      "provider",
      "versions",
      "docker",
      "--no-cache",
    ])
  })

  it("offers the newest version that fits and names the one held back", async () => {
    const cli = {
      run: vi.fn(async () => [
        { tag: "v2.0.0", requires: ">=1.34.0", compatible: false },
        { tag: "v1.6.0", compatible: true },
        { tag: "v1.5.0", current: true },
      ]),
    }

    await expect(
      checkProviderUpdates(cli as never, [{ name: "aws" }]),
    ).resolves.toEqual({
      aws: {
        current: "v1.5.0",
        latest: "v1.6.0",
        updateAvailable: true,
        unsupported: false,
        blocked: "v2.0.0",
        blockedRequires: ">=1.34.0",
      },
    })
  })

  it("offers no update when only versions that do not fit are newer", async () => {
    const cli = {
      run: vi.fn(async () => [
        { tag: "v2.0.0", requires: ">=1.34.0", compatible: false },
        { tag: "v1.5.0", current: true },
      ]),
    }

    const result = await checkProviderUpdates(cli as never, [{ name: "aws" }])

    expect(result.aws?.updateAvailable).toBe(false)
    expect(result.aws?.latest).toBe("v1.5.0")
    expect(result.aws?.blocked).toBe("v2.0.0")
  })
})

describe("a version newer than the latest release", () => {
  it("is not offered an update to the older latest release", async () => {
    const cli = {
      run: vi.fn(async () => [
        { tag: "v2.0.0-beta.1", current: true },
        { tag: "v1.6.0", compatible: true },
      ]),
    }

    const result = await checkProviderUpdates(cli as never, [{ name: "aws" }])

    expect(result.aws?.updateAvailable).toBe(false)
  })
})
