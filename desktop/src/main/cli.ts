import type { ChildProcess } from "node:child_process"
import { execFile as execFileCb, spawn } from "node:child_process"
import { closeSync, openSync, readFileSync } from "node:fs"
import { homedir } from "node:os"
import { createInterface } from "node:readline"
import type { Readable } from "node:stream"
import { promisify } from "node:util"
import type { CLIError, CliLogLine } from "../shared/cli-error.js"
import {
  cliErrorFromEnvelope,
  cliErrorFromLegacy,
} from "../shared/cli-error.js"
import { getAnalyticsDistinctId } from "./analytics.js"
import { desktopExecutablePath } from "./executable-path.js"
import { withTelemetryOptOut } from "./telemetry-env.js"

const execFile = promisify(execFileCb)
const MAX_CONCURRENT = 50
type CliLogFormat = "json" | "logfmt" | "text"
type CliResultFormat = "auto" | "json" | "text" | "plain"

function backpressureController(
  source: Readable,
): (r: void | Promise<void>) => void {
  let pending = 0
  return (result) => {
    if (!result || typeof (result as Promise<void>).then !== "function") return
    pending++
    if (pending === 1) source.pause()
    void (result as Promise<void>).finally(() => {
      if (--pending === 0) source.resume()
    })
  }
}

export interface StreamLine {
  /** Raw line text from the CLI (already ANSI-stripped upstream is not assumed). */
  raw: string
  /** Parsed zap JSON log line, if the line was valid JSON. */
  parsed?: CliLogLine
  /** Convenience: the structured cliError extracted from a parsed line, if any. */
  cliError?: CLIError
  /** Log level from the parsed line, if available. */
  level?: "info" | "warn" | "error"
}

export interface CliInvocationOptions {
  env?: NodeJS.ProcessEnv
  stdin?: string
  /** Explicit credential workflows handle unlock errors in their own dialog. */
  allowUnlockPrompt?: boolean
  /** Internal retry guard: never repeatedly prompt for one invocation. */
  unlockRetried?: boolean
  /** Raises the stdout cap of run() above Node's 1 MiB default. */
  maxBuffer?: number
  signal?: AbortSignal
}

export interface CliInvocationPolicy {
  diagnosticLogLevel: import("../shared/app-settings.js").LogLevel
  logFormat: CliLogFormat
  resultFormat: CliResultFormat
}

/**
 * Coerce an arbitrary zap level string into the narrow set the IPC payload uses.
 * Unknown levels map to "info".
 */
function normalizeLevel(level: unknown): "info" | "warn" | "error" | undefined {
  if (typeof level !== "string") return undefined
  const lower = level.toLowerCase()
  if (lower === "warn" || lower === "warning") return "warn"
  if (
    lower === "error" ||
    lower === "fatal" ||
    lower === "panic" ||
    lower === "dpanic"
  )
    return "error"
  return "info"
}

/**
 * Walk a multi-line stderr blob, parse each line as a zap JSON record, and
 * return the last `cliError` field encountered. Used by the non-streaming
 * `run`/`runRaw` paths where the entire stderr is delivered after exit.
 */
function extractCliErrorFromStderr(stderr: string): CLIError | undefined {
  let found: CLIError | undefined
  for (const line of stderr.split(/\r?\n/)) {
    const parsed = parseStderrLine(line)
    const direct = cliErrorFromEnvelope(parsed)
    const legacy = cliErrorFromLegacy(parsed)
    if (direct ?? legacy) found = direct ?? legacy
  }
  return found
}

/**
 * Parse command stdout when a command emits a status stream followed by its
 * result envelope. Commands that have no status events still take the fast
 * path through JSON.parse, while NDJSON output is resolved to its final
 * non-status value.
 */
function parseCommandResult<T>(stdout: string): T {
  const trimmed = stdout.trim()
  if (!trimmed) return JSON.parse(trimmed) as T

  try {
    const parsed = JSON.parse(trimmed) as unknown
    if (
      parsed &&
      typeof parsed === "object" &&
      !Array.isArray(parsed) &&
      (parsed as { kind?: unknown }).kind === "status"
    ) {
      throw new SyntaxError("CLI returned no JSON result")
    }
    return parsed as T
  } catch {
    let result: unknown
    for (const line of stdout.split(/\r?\n/)) {
      const candidate = line.trim()
      if (!candidate) continue
      try {
        const parsed = JSON.parse(candidate) as unknown
        if (
          parsed &&
          typeof parsed === "object" &&
          !Array.isArray(parsed) &&
          (parsed as { kind?: unknown }).kind === "status"
        ) {
          continue
        }
        result = parsed
      } catch {
        // Keep scanning: diagnostic lines are not command results.
      }
    }
    if (result !== undefined) return result as T
    throw new SyntaxError("CLI returned invalid JSON result")
  }
}

/**
 * Parse a single stderr line as a zap JSON record. Returns undefined when the
 * line is not valid JSON or not a plain object - callers should treat the line
 * as opaque text in that case.
 */
function parseStderrLine(line: string): CliLogLine | undefined {
  const trimmed = line.trim()
  if (!trimmed.startsWith("{")) return undefined
  try {
    const obj = JSON.parse(trimmed) as unknown
    if (obj && typeof obj === "object" && !Array.isArray(obj)) {
      return obj as CliLogLine
    }
  } catch {
    // not JSON - fall through
  }
  return undefined
}

/**
 * On macOS, GUI apps (including Electron) inherit a minimal PATH that excludes
 * Homebrew and user-local bin directories. This means separately installed tools
 * can be invisible to child processes or shadowed by a version-manager shim.
 * We augment PATH so all spawned CLI processes can find these tools.
 */
function buildEnv(): NodeJS.ProcessEnv {
  const baseEnv: NodeJS.ProcessEnv = { ...process.env, DEVSY_UI: "true" }
  const distinctId = getAnalyticsDistinctId()
  if (distinctId) {
    baseEnv.DEVSY_TELEMETRY_DISTINCT_ID = distinctId
  } else {
    delete baseEnv.DEVSY_TELEMETRY_DISTINCT_ID
  }

  if (process.platform !== "darwin") return baseEnv

  const currentPath = process.env.PATH ?? ""
  const mergedPath = desktopExecutablePath(
    currentPath,
    process.platform,
    homedir(),
  )
  if (mergedPath === currentPath) return baseEnv

  return {
    ...baseEnv,
    PATH: mergedPath,
  }
}

function requestedResultFormat(args: string[]): string | undefined {
  const index = args.findIndex(
    (arg) => arg === "--result-format" || arg.startsWith("--result-format="),
  )
  if (index === -1) return undefined
  const arg = args[index]
  return arg.includes("=") ? arg.split("=", 2)[1] : args[index + 1]
}

export function lastLogMessage(lines: string[]): string {
  for (const line of [...lines].reverse()) {
    try {
      const parsed = JSON.parse(line) as { message?: string; msg?: string }
      const message = parsed.message ?? parsed.msg
      if (message) return message
    } catch {
      if (line.trim()) return line.trim()
    }
  }
  return ""
}

export class CliRunner {
  private execPath: string
  private prefixArgs: string[]
  private env: NodeJS.ProcessEnv
  private running = 0
  private queue: Array<() => void> = []
  private policy: CliInvocationPolicy = {
    diagnosticLogLevel: "info",
    logFormat: "json",
    resultFormat: "json",
  }

  constructor(private binaryPath: string) {
    if (/\.[cm]?js$/.test(binaryPath)) {
      this.execPath = "node"
      this.prefixArgs = [binaryPath]
    } else {
      this.execPath = binaryPath
      this.prefixArgs = []
    }
    this.env = buildEnv()
  }

  private sessionPassphrase: string | undefined
  private unlockHandler?: () => Promise<string | undefined>

  setUnlockHandler(handler: () => Promise<string | undefined>): void {
    this.unlockHandler = handler
  }

  setSessionPassphrase(value: string | undefined): void {
    this.sessionPassphrase = value
  }

  hasSessionPassphrase(): boolean {
    return this.sessionPassphrase !== undefined
  }

  private commandNeedsSecret(args: string[]): boolean {
    const valueFlags = new Set([
      "--context",
      "-c",
      "--log-level",
      "--log-format",
      "--result-format",
      "--config",
      "--config-dir",
    ])
    let commandIndex = 0
    while (commandIndex < args.length && args[commandIndex].startsWith("-")) {
      const flag = args[commandIndex++]
      if (valueFlags.has(flag)) commandIndex++
    }
    const rootCommand = args[commandIndex]
    const command = args[commandIndex + 1]
    return (
      (rootCommand === "secret" &&
        ["set", "get", "delete", "list", "protection"].includes(command)) ||
      (rootCommand === "context" && ["delete", "rm"].includes(command)) ||
      (rootCommand === "workspace" && command === "up") ||
      rootCommand === "up"
    )
  }

  daemonEnv(): NodeJS.ProcessEnv {
    return this.invocationEnv([], {})
  }

  private invocationEnv(
    args: string[],
    options: CliInvocationOptions,
  ): NodeJS.ProcessEnv {
    const env = withTelemetryOptOut({ ...this.env, ...options.env })
    // Unlock material is withheld from unrelated commands.
    if (!this.commandNeedsSecret(args)) {
      delete env.DEVSY_SECRETS_PASSPHRASE
      delete env.DEVSY_SECRETS_PASSPHRASE_FILE
    } else if (
      options.env?.DEVSY_SECRETS_PASSPHRASE === undefined &&
      this.sessionPassphrase !== undefined
    ) {
      env.DEVSY_SECRETS_PASSPHRASE = this.sessionPassphrase
      delete env.DEVSY_SECRETS_PASSPHRASE_FILE
    }
    return env
  }

  private async unlockForRetry(
    args: string[],
    error: unknown,
    options: CliInvocationOptions,
  ): Promise<boolean> {
    if (
      options.allowUnlockPrompt === false ||
      !this.commandNeedsSecret(args) ||
      options.unlockRetried ||
      (error as { cliError?: CLIError })?.cliError?.code !==
        "unlock_required" ||
      !this.unlockHandler
    )
      return false
    const passphrase = await this.unlockHandler()
    if (passphrase === undefined) return false
    this.sessionPassphrase = passphrase
    return true
  }

  setDiagnosticLogLevel(
    level: import("../shared/app-settings.js").LogLevel,
  ): void {
    this.policy.diagnosticLogLevel = level
  }

  private argsWithLogLevel(args: string[]): string[] {
    const explicit = args.some(
      (arg) => arg === "--log-level" || arg.startsWith("--log-level="),
    )
    return [
      ...this.prefixArgs,
      ...args,
      ...(explicit ? [] : ["--log-level", this.policy.diagnosticLogLevel]),
    ]
  }

  private argsWithProtocol(
    args: string[],
    includeResultFormat = false,
  ): string[] {
    const fullArgs = this.argsWithLogLevel(args)
    const hasFlag = (flag: string) =>
      fullArgs.some((arg) => arg === flag || arg.startsWith(`${flag}=`))
    if (includeResultFormat && !hasFlag("--result-format")) {
      fullArgs.push("--result-format", this.policy.resultFormat)
    }
    if (!hasFlag("--log-format")) {
      fullArgs.push("--log-format", this.policy.logFormat)
    }
    return fullArgs
  }

  private acquire(): Promise<void> {
    if (this.running < MAX_CONCURRENT) {
      this.running++
      return Promise.resolve()
    }
    return new Promise((resolve) => {
      this.queue.push(() => {
        this.running++
        resolve()
      })
    })
  }

  private release(): void {
    this.running--
    const next = this.queue.shift()
    if (next) next()
  }

  async run<T>(args: string[], options: CliInvocationOptions = {}): Promise<T> {
    const requestedFormat =
      requestedResultFormat(args) ?? this.policy.resultFormat
    if (requestedFormat !== "json") {
      throw new Error(
        `run() parses JSON results; got --result-format=${requestedFormat}. Use runRaw() for non-JSON output`,
      )
    }
    await this.acquire()
    let released = false
    try {
      const fullArgs = this.argsWithProtocol(args, true)
      const stdout =
        options.stdin === undefined
          ? (
              await execFile(this.execPath, fullArgs, {
                env: this.invocationEnv(args, options),
                ...(options.maxBuffer === undefined
                  ? {}
                  : { maxBuffer: options.maxBuffer }),
                ...(options.signal === undefined
                  ? {}
                  : { signal: options.signal }),
              })
            ).stdout
          : await this.spawnWithStdin(
              fullArgs,
              options.stdin,
              this.invocationEnv(args, options),
            )
      return parseCommandResult<T>(stdout)
    } catch (error: unknown) {
      const wrapped = this.wrapError(error, options)
      this.release()
      released = true
      if (await this.unlockForRetry(args, wrapped, options)) {
        return this.run<T>(args, { ...options, unlockRetried: true })
      }
      throw wrapped
    } finally {
      if (!released) this.release()
    }
  }

  async runRaw(
    args: string[],
    options: CliInvocationOptions = {},
  ): Promise<string> {
    await this.acquire()
    let released = false
    try {
      if (options.stdin !== undefined)
        return await this.spawnWithStdin(
          this.argsWithProtocol(args),
          options.stdin,
          this.invocationEnv(args, options),
        )
      const { stdout } = await execFile(
        this.execPath,
        this.argsWithProtocol(args),
        {
          env: this.invocationEnv(args, options),
          ...(options.maxBuffer === undefined
            ? {}
            : { maxBuffer: options.maxBuffer }),
        },
      )
      return stdout
    } catch (error: unknown) {
      const wrapped = this.wrapError(error, options)
      this.release()
      released = true
      if (await this.unlockForRetry(args, wrapped, options)) {
        return this.runRaw(args, { ...options, unlockRetried: true })
      }
      throw wrapped
    } finally {
      if (!released) this.release()
    }
  }

  /** Writes `input` via stdin so secret values never appear in argv (e.g. `ps`). */
  async runRawStdin(
    args: string[],
    input: string,
    options: CliInvocationOptions = {},
  ): Promise<string> {
    await this.acquire()
    let released = false
    try {
      return await this.spawnWithStdin(
        this.argsWithProtocol(args),
        input,
        this.invocationEnv(args, options),
      )
    } catch (error: unknown) {
      const wrapped = this.wrapError(error, { ...options, stdin: input })
      this.release()
      released = true
      if (await this.unlockForRetry(args, wrapped, options)) {
        return this.runRawStdin(args, input, {
          ...options,
          unlockRetried: true,
        })
      }
      throw wrapped
    } finally {
      if (!released) this.release()
    }
  }

  // Uses spawn, not execFile: async execFile ignores { input } (Sync-only), which
  // would leave the child blocked reading stdin forever.
  private spawnWithStdin(
    args: string[],
    input: string,
    env: NodeJS.ProcessEnv,
  ): Promise<string> {
    return new Promise((resolve, reject) => {
      const child = spawn(this.execPath, args, { env })
      this.activeChildren.add(child)
      let stdout = ""
      let stderr = ""
      child.stdout.on("data", (d) => (stdout += d))
      child.stderr.on("data", (d) => (stderr += d))
      child.on("error", (err) => {
        this.activeChildren.delete(child)
        reject(err)
      })
      child.on("close", (code) => {
        this.activeChildren.delete(child)
        if (code === 0) {
          resolve(stdout)
          return
        }
        const err = new Error(
          `command failed with exit code ${code}`,
        ) as Error & { stderr: string; code: number | null }
        err.stderr = stderr
        err.code = code
        reject(err)
      })
      child.stdin.on("error", reject)
      child.stdin.end(input)
    })
  }

  private activeChildren = new Set<ChildProcess>()
  /**
   * Tracks streaming children by workspace so callers can cancel everything
   * tied to a workspace before destructive operations like delete. Without this,
   * still-running children continue to emit output after the CLI has unlinked
   * the workspace's log directory, causing ENOENT crashes in appendLog.
   */
  private childrenByWorkspace = new Map<string, Set<ChildProcess>>()
  /** Invalidates unlock retries without letting newer calls erase cancellation. */
  private workspaceCancellationGenerations = new Map<string, number>()

  private workspaceCancellationGeneration(workspaceId: string): number {
    return this.workspaceCancellationGenerations.get(workspaceId) ?? 0
  }

  async runStreaming(
    args: string[],
    onLine: (
      line: string,
      stream: "stdout" | "stderr",
      meta?: StreamLine,
    ) => void | Promise<void>,
    onExit: (code: number, cliError?: CLIError) => void,
    workspaceId?: string,
    options: CliInvocationOptions = {},
    retryCancellationGeneration?: number,
  ): Promise<ChildProcess> {
    // A retry keeps its originating generation. A new call captures the
    // latest generation, so it remains valid after an older call is canceled.
    const cancellationGeneration = workspaceId
      ? (retryCancellationGeneration ??
        this.workspaceCancellationGeneration(workspaceId))
      : undefined
    await this.acquire()
    if (
      workspaceId &&
      cancellationGeneration !==
        this.workspaceCancellationGeneration(workspaceId)
    ) {
      this.release()
      throw new Error("Workspace CLI invocation was cancelled")
    }
    const invocationEnv = this.invocationEnv(args, options)
    const credentials = [
      invocationEnv.DEVSY_SECRETS_PASSPHRASE,
      this.sessionPassphrase,
    ].filter((value): value is string => Boolean(value))
    const redact = (value: string) =>
      credentials.reduce(
        (text, credential) => text.replaceAll(credential, "***"),
        value,
      )
    const child = spawn(this.execPath, this.argsWithProtocol(args), {
      env: invocationEnv,
    })

    this.activeChildren.add(child)
    if (workspaceId) {
      let bucket = this.childrenByWorkspace.get(workspaceId)
      if (!bucket) {
        bucket = new Set()
        this.childrenByWorkspace.set(workspaceId, bucket)
      }
      bucket.add(child)
    }

    let lastCliError: CLIError | undefined
    let suppressCallbacks = false

    if (child.stdout) {
      const applyBackpressure = backpressureController(child.stdout)
      const rl = createInterface({ input: child.stdout })
      rl.on("line", (raw) => {
        if (suppressCallbacks) return
        const line = redact(raw)
        const parsed = parseStderrLine(line)
        const direct = cliErrorFromEnvelope(parsed)
        const statusError = parsed?.error as
          | { code?: string; message?: string }
          | undefined
        const cliError =
          direct ??
          (statusError?.code === "unlock_required"
            ? {
                code: "unlock_required",
                message: statusError.message ?? "Secret store unlock required",
              }
            : undefined)
        if (cliError) lastCliError = cliError
        if (
          cliError?.code === "unlock_required" &&
          !options.unlockRetried &&
          this.commandNeedsSecret(args) &&
          this.unlockHandler
        )
          return
        applyBackpressure(onLine(line, "stdout"))
      })
      // Store readline interface for cleanup
      ;(child as unknown as { _rlStdout?: typeof rl })._rlStdout = rl
    }

    if (child.stderr) {
      const applyBackpressure = backpressureController(child.stderr)
      const rl = createInterface({ input: child.stderr })
      rl.on("line", (raw) => {
        if (suppressCallbacks) return
        const line = redact(raw)
        const parsed = parseStderrLine(line)
        const direct = cliErrorFromEnvelope(parsed)
        const legacy = cliErrorFromLegacy(parsed)
        if (direct ?? legacy) lastCliError = direct ?? legacy
        if (
          (direct ?? legacy)?.code === "unlock_required" &&
          !options.unlockRetried &&
          this.commandNeedsSecret(args) &&
          this.unlockHandler
        )
          return
        const meta: StreamLine = {
          raw: line,
          parsed,
          cliError: direct ?? legacy,
          level: normalizeLevel(parsed?.level),
        }
        applyBackpressure(onLine(line, "stderr", meta))
      })
      // Store readline interface for cleanup
      ;(child as unknown as { _rlStderr?: typeof rl })._rlStderr = rl
    }
    // Expose a method to suppress callbacks (used by cancelFor timeout)
    ;(
      child as unknown as { _suppressCallbacks?: () => void }
    )._suppressCallbacks = () => {
      suppressCallbacks = true
    }

    let settled = false
    const finish = (code: number, cliError?: CLIError): void => {
      if (settled) return
      settled = true
      this.activeChildren.delete(child)
      if (workspaceId) {
        const bucket = this.childrenByWorkspace.get(workspaceId)
        if (bucket) {
          bucket.delete(child)
          if (bucket.size === 0) this.childrenByWorkspace.delete(workspaceId)
        }
      }
      this.release()
      if (
        cliError?.code === "unlock_failed" &&
        options.allowUnlockPrompt !== false
      )
        this.sessionPassphrase = undefined
      if (
        code !== 0 &&
        cliError?.code === "unlock_required" &&
        !options.unlockRetried &&
        this.commandNeedsSecret(args) &&
        this.unlockHandler
      ) {
        void this.unlockForRetry(args, { cliError }, options)
          .then(async (retry) => {
            if (
              retry &&
              (!workspaceId ||
                cancellationGeneration ===
                  this.workspaceCancellationGeneration(workspaceId))
            )
              await this.runStreaming(
                args,
                onLine,
                onExit,
                workspaceId,
                { ...options, unlockRetried: true },
                cancellationGeneration,
              )
            else onExit(code, cliError)
          })
          .catch(() => onExit(code, cliError))
      } else onExit(code, cliError)
    }

    // Expose finish for cancelFor timeout handling
    ;(child as unknown as { _finish?: typeof finish })._finish = finish

    // A spawn failure (missing binary, EACCES) emits "error" and never
    // "close". Without this, onExit never fires: callers that wrap this in a
    // promise hang forever, and the concurrency slot is never released.
    child.on("error", (err) => {
      finish(-1, { code: "spawn_failed", message: err.message })
    })

    child.on("close", (code) => {
      finish(code ?? -1, lastCliError)
    })

    return child
  }

  async startDetached(args: string[], logPath: string): Promise<number> {
    const out = openSync(logPath, "w")
    const child = spawn(this.execPath, this.argsWithProtocol(args), {
      env: this.invocationEnv(args, {}),
      detached: true,
      windowsHide: true,
      stdio: ["ignore", out, out],
    })
    closeSync(out)
    const early = await new Promise<number | null | "running">((resolve) => {
      const timer = setTimeout(() => resolve("running"), 1500)
      child.once("error", () => {
        clearTimeout(timer)
        resolve(1)
      })
      child.once("exit", (code) => {
        clearTimeout(timer)
        resolve(code)
      })
    })
    if (early !== "running" && early !== 0) {
      const tail = readFileSync(logPath, "utf8").trim().split("\n").slice(-5)
      throw new Error(lastLogMessage(tail) || "The command stopped.")
    }
    child.unref()
    return child.pid ?? 0
  }

  stream(args: string[]): ChildProcess {
    const child = spawn(this.execPath, this.argsWithProtocol(args, true), {
      env: this.invocationEnv(args, {}),
      windowsHide: true,
    })
    this.activeChildren.add(child)
    const forget = () => this.activeChildren.delete(child)
    child.once("error", forget)
    child.once("close", forget)
    return child
  }

  killAll(): void {
    for (const child of this.activeChildren) {
      child.kill("SIGTERM")
    }
  }

  /**
   * Terminate every streaming child tied to a workspace and resolve once they
   * have all closed. Resolves immediately if none are tracked. Must be awaited
   * before invoking `workspace delete` so late stdout cannot land on an
   * already-unlinked log file.
   */
  async cancelFor(workspaceId: string): Promise<void> {
    this.workspaceCancellationGenerations.set(
      workspaceId,
      this.workspaceCancellationGeneration(workspaceId) + 1,
    )
    const bucket = this.childrenByWorkspace.get(workspaceId)
    if (!bucket || bucket.size === 0) return

    const waits: Promise<void>[] = []
    for (const child of bucket) {
      let timedOut = false
      waits.push(
        new Promise<void>((resolve) => {
          let timer: ReturnType<typeof setTimeout> | null = setTimeout(() => {
            timer = null
            timedOut = true
            resolve()
          }, 2000)

          if (child.exitCode !== null || child.signalCode !== null) {
            if (timer) clearTimeout(timer)
            resolve()
            return
          }
          child.once("close", () => {
            if (timer) {
              clearTimeout(timer)
              timer = null
            }
            resolve()
          })
        }).then(() => {
          // If process did not close in time, forcefully kill and suppress late callbacks
          if (child.exitCode === null && child.signalCode === null) {
            // Run lifecycle cleanup BEFORE suppressing callbacks/removing listeners
            // so finish(...) can properly clean up sessions and call onExit
            if (timedOut) {
              const finishFn = (
                child as unknown as {
                  _finish?: (code: number, cliError?: CLIError) => void
                }
              )._finish
              if (finishFn) {
                finishFn(-1, {
                  code: "timeout",
                  message: "Process did not exit in time",
                })
              }
            }

            // Now suppress callbacks at the source
            const suppressFn = (
              child as unknown as { _suppressCallbacks?: () => void }
            )._suppressCallbacks
            if (suppressFn) suppressFn()

            // Close readline interfaces
            const rlStdout = (
              child as unknown as { _rlStdout?: { close: () => void } }
            )._rlStdout
            const rlStderr = (
              child as unknown as { _rlStderr?: { close: () => void } }
            )._rlStderr
            if (rlStdout) rlStdout.close()
            if (rlStderr) rlStderr.close()

            // Destroy streams to stop emitting data events
            if (child.stdout) {
              child.stdout.removeAllListeners()
              child.stdout.destroy()
            }
            if (child.stderr) {
              child.stderr.removeAllListeners()
              child.stderr.destroy()
            }

            child.removeAllListeners()
            child.kill("SIGKILL")
          }
        }),
      )
      child.kill("SIGTERM")
    }
    await Promise.all(waits)
  }

  static stripAnsi(str: string): string {
    // biome-ignore lint/suspicious/noControlCharactersInRegex: ANSI escape sequences use control characters by definition
    return str.replace(/\x1b\[[0-9;]*[a-zA-Zm]/g, "")
  }

  static resolveBinaryPath(resourcesPath: string): string {
    const binaryName = process.platform === "win32" ? "devsy.exe" : "devsy"
    const { join } = require("node:path")
    return join(resourcesPath, "bin", binaryName)
  }

  private wrapError(
    error: unknown,
    options: CliInvocationOptions = {},
  ): Error & { cliError?: CLIError } {
    const credentials = [
      this.sessionPassphrase,
      this.env.DEVSY_SECRETS_PASSPHRASE,
      options.env?.DEVSY_SECRETS_PASSPHRASE,
      options.stdin,
    ].filter((value): value is string => Boolean(value))
    const redact = (value: string) =>
      credentials.reduce(
        (text, credential) => text.replaceAll(credential, "***"),
        value,
      )

    if (error instanceof Error && "stderr" in error) {
      const stderr = CliRunner.stripAnsi(
        String((error as { stderr: string }).stderr),
      )
      const extracted = extractCliErrorFromStderr(stderr)
      const cliError = extracted
        ? {
            ...extracted,
            message: redact(extracted.message),
            hint: extracted.hint ? redact(extracted.hint) : undefined,
            context: extracted.context
              ? Object.fromEntries(
                  Object.entries(extracted.context).map(([key, value]) => [
                    redact(key),
                    redact(value),
                  ]),
                )
              : undefined,
          }
        : undefined
      if (
        cliError?.code === "unlock_failed" &&
        options.allowUnlockPrompt !== false
      )
        this.sessionPassphrase = undefined
      const message = cliError
        ? cliError.message
        : this.sanitizeMessage(stderr || error.message)
      const wrapped = new Error(redact(message)) as Error & {
        cliError?: CLIError
      }
      if (cliError) wrapped.cliError = cliError
      return wrapped
    }
    return error instanceof Error
      ? new Error(redact(this.sanitizeMessage(error.message)))
      : new Error(redact(String(error)))
  }

  /** Strip the full binary path from error messages to avoid exposing system paths to the user. */
  private sanitizeMessage(msg: string): string {
    const binPath = this.binaryPath
    if (binPath && msg.includes(binPath)) {
      return msg.replaceAll(binPath, "devsy")
    }
    return msg
  }
}
