import { describe, expect, it } from "vitest"
import {
  type Comparison,
  comparisonNeedsReview,
  comparisonSummary,
  parseAgentEntry,
  presentCandidate,
  suggestCompareName,
  validateCompareName,
} from "../../shared/compare.js"

function comparison(patch: Partial<Comparison>): Comparison {
  return {
    name: "demo",
    created: "2026-01-01T00:00:00Z",
    options: { task: "t", agents: [], tries: 1, source: "/repo" },
    candidates: [],
    ...patch,
  }
}

describe("compare presentation", () => {
  it("names every candidate state in plain words", () => {
    expect(presentCandidate({ state: "no_login" }).label).toBe("Not signed in")
    expect(presentCandidate({ state: "waiting" }).tone).toBe("attention")
    expect(presentCandidate({ state: "changed" }).tone).toBe("good")
  })

  it("summarizes a running, a finished and a kept comparison", () => {
    const candidates = [
      { id: "a", agent: "a", try: 1, state: "changed" as const },
      { id: "b", agent: "b", try: 1, state: "running" as const },
    ]
    expect(comparisonSummary(comparison({ candidates, running: true }))).toBe(
      "1 of 2 finished",
    )
    expect(comparisonSummary(comparison({ candidates }))).toBe(
      "Stopped with 1 of 2 finished",
    )
    const done = [candidates[0], { ...candidates[1], state: "failed" as const }]
    expect(comparisonSummary(comparison({ candidates: done }))).toBe(
      "1 of 2 ready to review",
    )
    expect(comparisonNeedsReview(comparison({ candidates: done }))).toBe(true)
    const kept = [{ ...done[0], branch: "compare/demo-a" }, done[1]]
    expect(comparisonSummary(comparison({ candidates: kept }))).toBe(
      "Kept a on compare/demo-a",
    )
    expect(comparisonNeedsReview(comparison({ candidates: kept }))).toBe(false)
  })

  it("validates and suggests names the CLI accepts", () => {
    expect(validateCompareName("retry-backoff")).toBeUndefined()
    expect(validateCompareName("Retry")).toBeDefined()
    expect(validateCompareName("")).toBeDefined()
    expect(suggestCompareName("Add sales tax to the cart", [])).toBe(
      "add-sales-tax",
    )
    expect(suggestCompareName("Add sales tax", ["add-sales-tax"])).toBe(
      "add-sales-tax-2",
    )
    expect(suggestCompareName("", [])).toBe("comparison")
  })

  it("splits name=command agents", () => {
    expect(parseAgentEntry("claude")).toEqual({ name: "claude", command: "" })
    expect(parseAgentEntry("mine=run --x=1")).toEqual({
      name: "mine",
      command: "run --x=1",
    })
  })
})
