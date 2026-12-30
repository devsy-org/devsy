import { isAbsolute } from "node:path"
import {
  type ComparePlan,
  type ComparePlannedCandidate,
  type CompareStartRequest,
  compareCandidateIds,
  parseAgentEntry,
} from "../../shared/compare.js"

function matchesCandidate(
  candidate: ComparePlannedCandidate | null,
  index: number,
  ids: string[],
  request: CompareStartRequest,
): boolean {
  const id = ids[index]
  const expectedProvider = request.candidateProviders?.[id] || request.provider
  const agent = parseAgentEntry(
    request.agents[Math.floor(index / request.tries)],
  )
  return (
    candidate?.id === id &&
    candidate.agent === agent.name &&
    candidate.try === (index % request.tries) + 1 &&
    typeof candidate.workspace === "string" &&
    /^[a-z0-9][a-z0-9-]*$/.test(candidate.workspace) &&
    typeof candidate.provider === "string" &&
    /^[a-z0-9-]{1,32}$/.test(candidate.provider) &&
    (!expectedProvider || candidate.provider === expectedProvider)
  )
}

export function validateComparePlan(
  output: unknown,
  request: CompareStartRequest,
): ComparePlan {
  const plan = output as ComparePlan | null
  const ids = compareCandidateIds(request.agents, request.tries)
  if (
    plan?.name !== request.name ||
    typeof plan.source !== "string" ||
    !isAbsolute(plan.source) ||
    plan.tries !== request.tries ||
    plan.hasTests !== Boolean(request.testCommand) ||
    !Number.isInteger(plan.parallel) ||
    plan.parallel < 1 ||
    plan.parallel > 16 ||
    !ids.length ||
    !Array.isArray(plan.candidates) ||
    plan.candidates.length !== ids.length ||
    !plan.candidates.every((candidate, index) =>
      matchesCandidate(candidate, index, ids, request),
    ) ||
    new Set(plan.candidates.map((candidate) => candidate.workspace)).size !==
      ids.length
  )
    throw new Error("The workspace preview does not match this comparison.")
  return plan
}
