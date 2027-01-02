import { describe, expect, it } from "vitest"
import type { CatalogAgent } from "$shared/image-catalog-types.js"
import { installedAgents } from "./agents.js"

const agent = (
  id: string,
  features: CatalogAgent["features"],
): CatalogAgent => ({
  id,
  name: id,
  publisher: "official",
  maintainer: "x",
  command: { "claude-code": "claude", codex: "codex" }[id],
  signIn: "Sign in.",
  features,
})

const catalog = [
  agent("claude-code", { node: {}, claude: {} }),
  agent("codex", { node: {}, npm: { package: "@openai/codex" } }),
  agent("mystery", { mystery: {} }),
]

describe("installedAgents", () => {
  it("lists the agents whose features the workspace was created with", () => {
    const saved = JSON.stringify({
      node: {},
      claude: {},
      npm: { package: "@openai/codex" },
    })
    expect(installedAgents(saved, catalog).map((a) => a.command)).toEqual([
      "claude",
      "codex",
    ])
  })

  it("needs every feature and matching options", () => {
    const saved = JSON.stringify({ node: {}, npm: { package: "other" } })
    expect(installedAgents(saved, catalog)).toEqual([])
  })

  it("ignores missing or unreadable features and unknown agents", () => {
    expect(installedAgents(undefined, catalog)).toEqual([])
    expect(installedAgents("not json", catalog)).toEqual([])
    expect(installedAgents(JSON.stringify({ mystery: {} }), catalog)).toEqual(
      [],
    )
  })
})
