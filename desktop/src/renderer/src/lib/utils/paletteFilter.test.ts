import { describe, expect, it } from "vitest"
import { paletteFilter } from "./paletteFilter.js"

describe("paletteFilter", () => {
  it("does not match letters scattered across a value", () => {
    expect(paletteFilter("test-workspace docker", "stop")).toBe(0)
  })

  it("ranks a value that starts with the query first", () => {
    expect(paletteFilter("Stop test-workspace", "stop")).toBe(1)
    expect(paletteFilter("New Workspace", "work")).toBe(0.5)
  })

  it("requires every word in any order", () => {
    expect(paletteFilter("Stop test-workspace", "test stop")).toBe(0.5)
    expect(paletteFilter("Stop test-workspace", "stop dev")).toBe(0)
  })
})
