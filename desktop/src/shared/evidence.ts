export interface EvidenceDiscovery {
  goalIds: string[]
}

export interface EvidenceRequest {
  repository: string
  goalId: string
  commit: string
}

export interface EvidenceResult {
  status: "delivered" | "unmet" | "mismatch"
  outcome: string
  problems: string[]
}

export type EvidenceBundleResult =
  | { status: "canceled" | "shallow" }
  | { status: "saved"; path: string }

export function isFullEvidenceCommit(commit: string): boolean {
  return (
    (commit.length === 40 || commit.length === 64) && !/[^0-9a-f]/.test(commit)
  )
}

export function evidenceResult(
  stdout: string,
  code: number,
  request: EvidenceRequest,
): EvidenceResult {
  const value: unknown = JSON.parse(stdout)
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Invalid verification result")
  const record = value as Record<string, unknown>
  if (
    record.id !== request.goalId ||
    typeof record.outcome !== "string" ||
    !record.outcome ||
    typeof record.matches !== "boolean" ||
    !Array.isArray(record.problems) ||
    !record.problems.every((problem: unknown) => typeof problem === "string")
  )
    throw new Error("Invalid verification result")
  const problems = record.problems
  if (
    code === 0 &&
    record.matches &&
    record.outcome === "delivered" &&
    problems.length === 0
  )
    return { status: "delivered", outcome: record.outcome, problems }
  if (
    code === 3 &&
    record.matches &&
    problems.length === 0 &&
    (record.outcome !== "delivered" || request.commit !== "")
  )
    return { status: "unmet", outcome: record.outcome, problems }
  if (code === 2 && !record.matches && problems.length > 0)
    return { status: "mismatch", outcome: record.outcome, problems }
  throw new Error("Invalid verification result")
}
