import type { CLIError } from "../../shared/cli-error.js"

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

export function cliErrorOrFallback(error: unknown, code: string): CLIError {
  const cliError = (error as { cliError?: CLIError }).cliError
  return cliError ?? { code, message: errorMessage(error) }
}

export const secretRequestDenied = {
  ok: false as const,
  message: "Secret operations require the main application window.",
}
