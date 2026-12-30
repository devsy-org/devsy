import type { CompareCheckResult, Comparison, MatrixResult } from "./client.ts"

export const ErrorCode = {
  WorkspaceNotFound: "workspace_not_found",
  WorkspaceNotRunning: "workspace_not_running",
  WorkspaceExists: "workspace_exists",
  WorkspaceUntrusted: "workspace_untrusted",
  BuildFailedRecoverable: "BUILD_FAILED_RECOVERABLE",
  DockerDaemonUnreachable: "docker_daemon_unreachable",
  CLITooOld: "cli_too_old",
  Unknown: "UNKNOWN",
} as const

export class DevsyError extends Error {
  readonly code: string
  readonly hint: string
  readonly exitCode: number
  comparison?: Comparison
  checkResult?: CompareCheckResult
  matrixResult?: MatrixResult

  constructor(code: string, message: string, hint = "", exitCode = 0) {
    super(hint ? `${message} (${hint})` : message)
    this.name = "DevsyError"
    this.code = code
    this.hint = hint
    this.exitCode = exitCode
  }
}

export class ExitError extends Error {
  readonly code: number
  readonly stderr: string
  checkResult?: CompareCheckResult
  matrixResult?: MatrixResult

  constructor(code: number, stderr = "") {
    const detail = stderr ? `: ${stderr}` : ""
    super(`command exited with status ${code}${detail}`)
    this.name = "ExitError"
    this.code = code
    this.stderr = stderr
  }
}

export interface Envelope {
  kind: string
  code?: string
  message?: string
  hint?: string
  containerId?: string
  remoteUser?: string
  remoteWorkspaceFolder?: string
  runId?: string
}

const commandExitPrefix = "SSH command failed with exit code "
const oldCLIMarker = /unknown flag: --(no-host-credentials|require-trust|trust)/

export function toError(
  envelope: Envelope | undefined,
  exitCode: number,
  stderr: string,
): Error {
  const message = envelope?.message ?? stderr.trim()
  if (oldCLIMarker.test(message)) {
    return new DevsyError(
      ErrorCode.CLITooOld,
      "the devsy CLI is too old for this SDK",
      "update to devsy 1.33.0 or later",
      exitCode,
    )
  }
  if (envelope && message === `${commandExitPrefix}${exitCode}`) {
    return new ExitError(exitCode)
  }
  return new DevsyError(
    envelope?.code ?? ErrorCode.Unknown,
    message || `devsy exited with status ${exitCode}`,
    envelope?.hint,
    exitCode,
  )
}
