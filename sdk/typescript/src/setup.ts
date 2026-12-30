import type { CallOptions } from "./client.ts"

export interface SetupStatusOptions extends CallOptions {
  timeoutMs?: number
}

export interface SetupVerdict {
  runId: string
  commandState: string
  captureState: string
  complete: boolean
  passed: boolean
  failed: string[]
  unresolved: string[]
}

export function setupStatusArgs(
  name: string,
  runId: string,
  timeoutMs = 0,
): string[] {
  if (!runId.trim() || runId === "latest") {
    throw new Error("an exact run ID is required")
  }
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 0) {
    throw new Error("wait timeout must be a nonnegative number of milliseconds")
  }
  const args = ["workspace", "setup-status", `--run=${runId}`]
  if (timeoutMs > 0) args.push(`--timeout=${timeoutMs}ms`)
  return [...args, "--", name]
}

export function parseSetupVerdict(
  out: string,
  runId: string,
): SetupVerdict | undefined {
  let verdict: Partial<SetupVerdict> | null
  try {
    verdict = JSON.parse(out)
  } catch {
    return undefined
  }
  if (verdict?.runId !== runId || !hasVerdictFields(verdict)) return undefined
  const { complete, passed, commandState, captureState, failed, unresolved } =
    verdict
  if (complete && captureState !== "complete") return undefined
  const shouldPass =
    complete &&
    commandState === "succeeded" &&
    !failed.length &&
    !unresolved.length
  return passed === shouldPass ? verdict : undefined
}

function hasVerdictFields(
  verdict: Partial<SetupVerdict>,
): verdict is SetupVerdict {
  return (
    nonemptyString(verdict.commandState) &&
    nonemptyString(verdict.captureState) &&
    typeof verdict.complete === "boolean" &&
    typeof verdict.passed === "boolean" &&
    validIDs(verdict.failed) &&
    validIDs(verdict.unresolved)
  )
}

function nonemptyString(value: unknown): value is string {
  return typeof value === "string" && value !== ""
}

function validIDs(value: unknown): value is string[] {
  return Array.isArray(value) && value.every(nonemptyString)
}
