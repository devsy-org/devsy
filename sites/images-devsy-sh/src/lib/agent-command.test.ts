import { describe, expect, it } from "vitest"
import { agentCommand } from "./agent-command"

describe("agentCommand", () => {
  it("passes the agent's features to workspace up", () => {
    const command = agentCommand({
      id: "a",
      name: "A",
      publisher: "official",
      maintainer: "A",
      url: "https://example.com",
      features: { "ghcr.io/x/a:1": {} },
    })
    expect(command).toBe(
      `devsy workspace up . --features '{"ghcr.io/x/a:1":{}}'`,
    )
  })

  it("escapes apostrophes for the shell", () => {
    const command = agentCommand({
      id: "a",
      name: "A",
      publisher: "official",
      maintainer: "A",
      url: "https://example.com",
      features: { "ghcr.io/x/a:1": { label: "O'Reilly" } },
    })
    expect(command).toContain(`O'\\''Reilly`)
  })
})
