import type { BrowserWindow } from "electron"
import type { CLIError, OperationStatus } from "../../shared/cli-error.js"
import type { StreamLine } from "../cli.js"
import { mainLog } from "../logging.js"
import { sendRendererEvent } from "../renderer-events.js"

/** Format a line in zap console format so log-parser.ts can parse it. */
export function formatLogLine(
  line: string,
  level: "INFO" | "ERROR" = "INFO",
): string {
  return `${new Date().toISOString()}\t${level}\t${line}`
}

export function displayCliLine(line: string, meta?: StreamLine): string {
  return meta?.cliError
    ? formatLogLine(meta.cliError.message, "ERROR")
    : formatLogLine(line)
}

export interface ProgressSink {
  line(formatted: string): boolean
  close(): Promise<void>
  done(
    finalLine: string,
    extra?: {
      level?: "info" | "warn" | "error"
      cliError?: CLIError
      success?: boolean
    },
  ): Promise<string | undefined>
}

const minEnvironmentSecretBytes = 4

function isFlagValue(value: string): boolean {
  return (
    Buffer.byteLength(value) < minEnvironmentSecretBytes ||
    ["true", "false", "null"].includes(value.toLowerCase())
  )
}

export function redactSensitiveText(value: string): string {
  const secrets = Object.entries(process.env)
    .filter(
      ([name, secret]) =>
        secret &&
        !isFlagValue(secret) &&
        /(PASSWORD|PASSWD|TOKEN|SECRET|API_KEY|APIKEY|AUTH|CREDENTIAL|PRIVATE_KEY|ACCESS_KEY)/i.test(
          name,
        ),
    )
    .map(([, secret]) => secret as string)
    .sort((a, b) => b.length - a.length)
  const redacted = secrets.reduce(
    (text, secret) => text.split(secret).join("***"),
    value,
  )
  return redacted
    .replace(/(https?:\/\/)[^\s/@]+@/gi, "$1***@")
    .replace(/(authorization\s*[:=]\s*(?:bearer|basic)\s+)[^\s,]+/gi, "$1***")
}

export function redactCLIError(error: CLIError): CLIError {
  return {
    ...error,
    message: redactSensitiveText(error.message),
    hint: error.hint ? redactSensitiveText(error.hint) : undefined,
    context: error.context
      ? Object.fromEntries(
          Object.entries(error.context).map(([key, value]) => [
            redactSensitiveText(key),
            redactSensitiveText(value),
          ]),
        )
      : undefined,
  }
}

export function redactOperationStatus(value: OperationStatus): OperationStatus {
  return {
    ...value,
    phase: redactSensitiveText(value.phase),
    step: value.step ? redactSensitiveText(value.step) : undefined,
    operationId: value.operationId
      ? redactSensitiveText(value.operationId)
      : undefined,
    parentOperationId: value.parentOperationId
      ? redactSensitiveText(value.parentOperationId)
      : undefined,
    error: value.error
      ? {
          ...value.error,
          code: value.error.code
            ? redactSensitiveText(value.error.code)
            : undefined,
          message: redactSensitiveText(value.error.message),
          hint: value.error.hint
            ? redactSensitiveText(value.error.hint)
            : undefined,
          context: value.error.context
            ? Object.fromEntries(
                Object.entries(value.error.context).map(([key, text]) => [
                  redactSensitiveText(key),
                  redactSensitiveText(text),
                ]),
              )
            : undefined,
        }
      : undefined,
  }
}

export function createLogSink(
  getWin: () => BrowserWindow | null,
  commandId: string,
  appendLog?: (line: string) => boolean,
  flush?: () => Promise<void>,
): ProgressSink {
  const FLUSH_MS = 64
  const MAX_BATCH = 250
  let buf: string[] = []
  let finished = false
  let timer: ReturnType<typeof setTimeout> | null = null

  function post(
    done: boolean,
    extra?: {
      message?: string
      level?: "info" | "warn" | "error"
      cliError?: CLIError
      success?: boolean
    },
  ): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    if (!done && buf.length === 0) return
    const lines = buf
    buf = []
    sendRendererEvent(getWin, "command-progress", {
      commandId,
      lines: lines.map(redactSensitiveText),
      done,
      ...(extra
        ? {
            ...extra,
            message: extra.message
              ? redactSensitiveText(extra.message)
              : undefined,
            cliError: extra.cliError
              ? redactCLIError(extra.cliError)
              : undefined,
          }
        : {}),
    })
  }

  return {
    line(formatted) {
      if (finished) return true
      const safeLine = redactSensitiveText(formatted)
      const ok = appendLog?.(safeLine) ?? true
      buf.push(safeLine)
      if (buf.length >= MAX_BATCH) post(false)
      else if (!timer) timer = setTimeout(() => post(false), FLUSH_MS)
      return ok
    },
    async close() {
      if (finished) return
      finished = true
      post(false)
      try {
        await flush?.()
      } catch (error) {
        mainLog.warn("[workspace-operation] log flush failed", error)
      }
    },
    async done(finalLine, extra) {
      if (finished) return
      finished = true
      const safeLine = redactSensitiveText(finalLine)
      buf.push(safeLine)
      let flushError: string | undefined
      try {
        try {
          appendLog?.(safeLine)
        } finally {
          await flush?.()
        }
      } catch (error) {
        flushError = redactSensitiveText(
          `Workspace log could not be saved: ${error instanceof Error ? error.message : String(error)}`,
        )
        mainLog.warn("[workspace-operation] log flush failed", error)
      }
      post(true, { message: finalLine, ...extra })
      return flushError
    },
  }
}
