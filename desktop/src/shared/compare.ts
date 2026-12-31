export type CandidateState =
  | "pending"
  | "running"
  | "changed"
  | "unchanged"
  | "waiting"
  | "no_login"
  | "failed"
  | "cancelled"

export interface CompareCandidate {
  id: string
  agent: string
  try: number
  workspace?: string
  provider?: string
  state: CandidateState
  step?: string
  error?: string
  warning?: string
  lastOutput?: string
  files?: number
  insertions?: number
  deletions?: number
  tests?: string
  agentSeconds?: number
  branch?: string
  tree?: string
  unsaved?: boolean
  outcome?: CandidateState
  outcomeError?: string
}

export interface CompareFileChange {
  path: string
  status: string
  added: number
  removed: number
  binary?: boolean
  only?: boolean
}

export interface CompareReview {
  id: string
  files: CompareFileChange[]
  watch?: string[]
}

export interface CompareAgent {
  name: string
  command: string
}

export interface CompareOptions {
  task: string
  agents: CompareAgent[]
  tries: number
  source: string
  provider?: string
  includeUncommitted?: boolean
  testCommand?: string
}

export interface Comparison {
  name: string
  created: string
  options: CompareOptions
  base?: string
  baseBranch?: string
  warning?: string
  pid?: number
  running?: boolean
  candidates: CompareCandidate[]
  review?: CompareReview[]
}

export interface CompareCheckRequest {
  name: string
  candidate: string
  tree: string
  provider: string
  command: string
}

export interface CompareCheckResult {
  comparison: string
  candidate: string
  tree: string
  provider: string
  passed: boolean
}

export const MAX_COMPARE_PROVIDERS = 16

export interface CompareMatrixRequest
  extends Omit<CompareCheckRequest, "provider"> {
  context: string
  providers: string[]
}

export interface CompareMatrixTarget {
  provider: string
  ran: boolean
  passed: boolean
  phase?: "preparation" | "command"
  outcome?: "not_run" | "passed" | "failed"
  reason?: "preparation_failed" | "command_failed" | "canceled" | "timed_out"
  cleanup_failed?: boolean
}

export interface CompareMatrixResult
  extends Omit<CompareCheckResult, "provider"> {
  targets: CompareMatrixTarget[]
}

export interface CompareStartRequest {
  context?: string
  name: string
  source: string
  task: string
  agents: string[]
  tries: number
  provider?: string
  candidateProviders?: Record<string, string>
  testCommand?: string
  includeUncommitted?: boolean
}

export interface ComparePlannedCandidate {
  id: string
  agent: string
  try: number
  workspace: string
  provider: string
}

export interface ComparePlan {
  name: string
  source: string
  tries: number
  hasTests: boolean
  parallel: number
  candidates: ComparePlannedCandidate[]
}

export type CompareTone = "active" | "good" | "attention" | "bad" | "idle"

export interface CandidatePresentation {
  label: string
  tone: CompareTone
  hint?: string
}

const STATES: Record<CandidateState, CandidatePresentation> = {
  pending: { label: "Waiting to start", tone: "idle" },
  running: { label: "Working", tone: "active" },
  changed: { label: "Made a change", tone: "good" },
  unchanged: {
    label: "No change",
    tone: "idle",
    hint: "The agent finished without changing a file. It may have ended with a question.",
  },
  waiting: {
    label: "Needs an answer",
    tone: "attention",
    hint: "The agent stopped to ask something. Answer it to let it continue.",
  },
  no_login: {
    label: "Not signed in",
    tone: "attention",
    hint: "Sign this agent in, then run the comparison again.",
  },
  failed: { label: "Failed", tone: "bad" },
  cancelled: { label: "Stopped", tone: "idle" },
}

export function presentCandidate(
  candidate: Pick<CompareCandidate, "state">,
): CandidatePresentation {
  return STATES[candidate.state] ?? { label: candidate.state, tone: "idle" }
}

export function candidateFinished(
  candidate: Pick<CompareCandidate, "state">,
): boolean {
  return candidate.state !== "pending" && candidate.state !== "running"
}

export function candidateResumable(
  candidate: Pick<CompareCandidate, "state" | "unsaved">,
): boolean {
  if (candidate.unsaved) return true
  return ["pending", "running", "cancelled", "no_login"].includes(
    candidate.state,
  )
}

export function comparisonSummary(comparison: Comparison): string {
  const total = comparison.candidates.length
  const kept = comparison.candidates.find((c) => c.branch)
  if (kept) return `Kept ${kept.id} on ${kept.branch}`
  const done = comparison.candidates.filter(candidateFinished).length
  if (comparison.running) return `${done} of ${total} finished`
  if (done < total) return `Stopped with ${done} of ${total} finished`
  const count = (state: CandidateState) =>
    comparison.candidates.filter((c) => c.state === state).length
  const waiting = count("waiting")
  if (waiting > 0) return `${waiting} of ${total} waiting for an answer`
  const changed = count("changed")
  if (changed === 0) {
    const signedOut = count("no_login")
    if (signedOut > 0) return `${signedOut} of ${total} not signed in`
    return "No candidate made a change"
  }
  return `${changed} of ${total} ready to review`
}

export function comparisonNeedsReview(comparison: Comparison): boolean {
  return (
    !comparison.running &&
    !comparison.candidates.some((c) => c.branch) &&
    comparison.candidates.some((c) => c.state === "changed")
  )
}

const NAME_PATTERN = /^[a-z0-9][a-z0-9-]{0,29}$/

export function validateCompareName(name: string): string | undefined {
  if (!name) return "Give the comparison a name."
  if (!NAME_PATTERN.test(name))
    return "Use lowercase letters, digits and dashes, starting with a letter or digit."
  return undefined
}

export function suggestCompareName(task: string, taken: string[]): string {
  const words = task
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, " ")
    .trim()
    .split(" ")
    .filter(Boolean)
    .slice(0, 3)
  const base = (words.join("-") || "comparison").slice(0, 24)
  if (!taken.includes(base)) return base
  for (let n = 2; n < 100; n++) {
    if (!taken.includes(`${base}-${n}`)) return `${base}-${n}`
  }
  return `${base.slice(0, 16)}-${Date.now()}`
}

export function compareCandidateIds(agents: string[], tries: number): string[] {
  if (!Number.isInteger(tries) || tries < 1 || tries > 8) return []
  return agents.flatMap((entry) => {
    const name = parseAgentEntry(entry).name
    return Array.from({ length: tries }, (_, index) =>
      tries === 1 ? name : `${name}-${index + 1}`,
    )
  })
}

export function parseAgentEntry(entry: string): CompareAgent {
  const index = entry.indexOf("=")
  if (index < 0) return { name: entry.trim(), command: "" }
  return {
    name: entry.slice(0, index).trim(),
    command: entry.slice(index + 1).trim(),
  }
}
