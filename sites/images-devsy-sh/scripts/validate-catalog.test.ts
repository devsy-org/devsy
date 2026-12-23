import { describe, expect, it } from "vitest"
import { validateCatalog } from "./validate-catalog"

const OK = {
  version: 1,
  categories: [{ id: "languages", label: "Languages" }],
  images: [
    { id: "py", ref: "img:1", name: "Python", categories: ["languages"] },
  ],
}

describe("validateCatalog", () => {
  it("returns no errors for a valid catalog", () => {
    expect(validateCatalog(OK)).toEqual([])
  })

  it("flags a structurally malformed catalog", () => {
    const errors = validateCatalog({
      version: 1,
      categories: [],
      images: [{ id: "x" }],
    })
    expect(errors.some((e) => e.includes("schema"))).toBe(true)
  })

  it("flags duplicate image ids", () => {
    const dup = {
      ...OK,
      images: [
        { id: "py", ref: "a:1", name: "A", categories: ["languages"] },
        { id: "py", ref: "b:1", name: "B", categories: ["languages"] },
      ],
    }
    expect(validateCatalog(dup).some((e) => e.includes("duplicate"))).toBe(true)
  })

  it("flags an image referencing an unknown category", () => {
    const bad = {
      ...OK,
      images: [{ id: "py", ref: "a:1", name: "A", categories: ["nope"] }],
    }
    expect(
      validateCatalog(bad).some((e) => e.includes("unknown category")),
    ).toBe(true)
  })

  it("flags agents that cannot be installed together", () => {
    const agent = {
      name: "A",
      publisher: "community",
      maintainer: "A",
      url: "https://example.com",
    }
    const errors = validateCatalog({
      ...OK,
      agents: [
        {
          ...agent,
          id: "a",
          features: { "ghcr.io/x/npm:1": { package: "a" } },
        },
        {
          ...agent,
          id: "b",
          features: { "ghcr.io/x/npm:1": { package: "b" }, "ghcr.io/x/c": {} },
        },
      ],
    })
    expect(errors).toEqual([
      "agent b sets different options for: ghcr.io/x/npm:1",
      "agent b has an untagged feature: ghcr.io/x/c",
    ])
  })
})
