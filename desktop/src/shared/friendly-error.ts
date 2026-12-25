export interface ErrorFailure {
  code?: string
  message: string
  hint?: string
  context?: Record<string, string>
}

export interface FriendlyError {
  summary: string
  next?: string
  details?: string
}

const SUMMARIES: Record<string, string> = {
  docker_daemon_unreachable: "Docker isn't running.",
  docker_not_installed: "Devsy can't find Docker on this computer.",
  docker_permission_denied: "You don't have permission to use Docker.",
  image_not_found: "The container image doesn't exist.",
  registry_auth_failed: "The image registry refused access.",
  registry_unreachable: "Devsy couldn't reach the image registry.",
  disk_full: "The disk is full.",
  port_in_use: "A port the workspace needs is already in use.",
  lifecycle_command_failed: "A setup command in this project failed.",
  BUILD_FAILED_RECOVERABLE: "The dev container could not be built.",
  ssh_unreachable: "Devsy couldn't reach the machine over SSH.",
  ssh_auth_failed: "The machine rejected the SSH sign-in.",
  ssh_host_key_rejected: "The machine's SSH host key doesn't match.",
  RATE_LIMITED: "A service is limiting how often Devsy can ask it.",
  deadline_exceeded: "The operation took too long.",
  workspace_untrusted: "You did not trust this workspace's source.",
}

const NEXT_STEPS: Record<string, string> = {
  BUILD_FAILED_RECOVERABLE:
    "Check the Dockerfile and features, or reopen in a recovery container.",
  RATE_LIMITED:
    "Wait a few minutes, or sign in to that service, then try again.",
  deadline_exceeded: "Try again.",
  workspace_untrusted: "Start it again to be asked again.",
}

function effectiveCode(failure: ErrorFailure): string | undefined {
  const cause =
    failure.code === "BUILD_FAILED_RECOVERABLE"
      ? failure.context?.cause
      : undefined
  return cause && SUMMARIES[cause] ? cause : failure.code
}

export function friendlyError(
  failure: ErrorFailure | undefined,
): FriendlyError | undefined {
  const code = failure && effectiveCode(failure)
  if (!failure || !code || !Object.hasOwn(SUMMARIES, code)) return undefined
  const summary = SUMMARIES[code]
  return {
    summary,
    next: NEXT_STEPS[code] ?? failure.hint,
    details: code === "workspace_untrusted" ? undefined : failure.message,
  }
}
