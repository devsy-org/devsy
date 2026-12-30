import { homedir, platform } from "node:os"
import { dirname } from "node:path"
import type { BrowserWindow } from "electron"
import type { IPty } from "node-pty"
import { desktopExecutablePath } from "./executable-path.js"
import { withTelemetryOptOut } from "./telemetry-env.js"

// Lazy-load node-pty so the app can start even when the native module is unavailable
// (e.g. during e2e tests where native bindings aren't rebuilt for Electron's ABI).
let ptyModule: typeof import("node-pty") | null = null

function requirePty(): typeof import("node-pty") {
  if (!ptyModule) {
    try {
      // eslint-disable-next-line @typescript-eslint/no-require-imports
      ptyModule = require("node-pty") as typeof import("node-pty")
    } catch (err) {
      throw new Error(
        "Failed to load node-pty native module. Run: npx electron-rebuild -f -w node-pty",
        { cause: err },
      )
    }
  }
  return ptyModule
}

interface PtyDeps {
  binaryPath: string
  getMainWindow: () => BrowserWindow | null
  spawnPty?: typeof import("node-pty").spawn
}

interface SshSessionOptions {
  diagnosticLogPath?: string
  context?: string
}

export function sshTerminalArgs(workspaceId: string): string[] {
  return ["--log-level=error", "workspace", "ssh", workspaceId]
}

export class PtyManager {
  private sessions = new Map<string, IPty>()
  /**
   * Reverse index from workspace ID to its active session IDs, so a workspace
   * delete can terminate every SSH session tied to that workspace before the
   * CLI unlinks the workspace state directory.
   */
  private sessionsByWorkspace = new Map<string, Set<string>>()
  private env: Record<string, string>

  constructor(private deps: PtyDeps) {
    // Build an augmented PATH so shells spawned from the Electron GUI can find
    // the bundled devsy binary and common macOS tool directories.
    const currentPath = desktopExecutablePath(
      process.env.PATH ?? "",
      platform(),
      homedir(),
    )
    const extraDirs = [dirname(deps.binaryPath)]
    const missing = extraDirs.filter((d) => !currentPath.split(":").includes(d))
    const augmentedPath =
      missing.length > 0 ? `${missing.join(":")}:${currentPath}` : currentPath
    this.env = {
      ...process.env,
      TERM: "xterm-256color",
      PATH: augmentedPath,
    } as Record<string, string>
  }

  createSession(cols: number, rows: number): string {
    const spawn = this.deps.spawnPty ?? requirePty().spawn
    const shell =
      platform() === "win32" ? "powershell.exe" : process.env.SHELL || "/bin/sh"

    const sessionId = crypto.randomUUID()
    const proc = spawn(shell, [], {
      name: "xterm-256color",
      cols,
      rows,
      cwd: homedir(),
      env: withTelemetryOptOut(this.env),
    })

    this.wire(sessionId, proc)
    return sessionId
  }

  createSshSession(
    workspaceId: string,
    cols: number,
    rows: number,
    { diagnosticLogPath, context }: SshSessionOptions = {},
  ): string {
    const spawn = this.deps.spawnPty ?? requirePty().spawn
    const sessionId = crypto.randomUUID()
    const args = sshTerminalArgs(workspaceId)
    if (context) args.push("--context", context)
    const proc = spawn(this.deps.binaryPath, args, {
      name: "xterm-256color",
      cols,
      rows,
      env: withTelemetryOptOut({
        ...this.env,
        ...(diagnosticLogPath
          ? {
              DEVSY_GPG_FORWARD_DIAGNOSTIC_FILE: diagnosticLogPath,
              DEVSY_GPG_FORWARD_SESSION_ID: sessionId,
            }
          : {}),
      }),
    })

    this.wire(sessionId, proc, workspaceId)
    return sessionId
  }

  hasWorkspaceSessions(workspaceId: string): boolean {
    return (this.sessionsByWorkspace.get(workspaceId)?.size ?? 0) > 0
  }

  /**
   * Kill every SSH session for a workspace and resolve once all PTY children
   * have exited. Resolves immediately if no sessions are tracked.
   */
  async cancelFor(workspaceId: string): Promise<void> {
    const sessionIds = this.sessionsByWorkspace.get(workspaceId)
    if (!sessionIds || sessionIds.size === 0) return

    const waits: Promise<void>[] = []
    for (const id of sessionIds) {
      const proc = this.sessions.get(id)
      if (!proc) continue
      let timedOut = false
      waits.push(
        new Promise<void>((resolve) => {
          let timer: ReturnType<typeof setTimeout> | null = setTimeout(() => {
            timer = null
            timedOut = true
            disposable.dispose()
            resolve()
          }, 2000)

          const disposable = proc.onExit(() => {
            if (timer) {
              clearTimeout(timer)
              timer = null
            }
            disposable.dispose()
            resolve()
          })
        }).then(() => {
          // If PTY did not exit in time, forcefully kill and suppress late callbacks
          if (!timedOut) return
          try {
            // Run lifecycle cleanup BEFORE removing listeners so terminal:exit is sent
            const stillInSessions = this.sessions.has(id)
            if (stillInSessions) {
              this.sessions.delete(id)
              if (workspaceId) {
                const bucket = this.sessionsByWorkspace.get(workspaceId)
                if (bucket) {
                  bucket.delete(id)
                  if (bucket.size === 0)
                    this.sessionsByWorkspace.delete(workspaceId)
                }
              }
              this.send("terminal:exit", {
                sessionId: id,
                exitCode: -1,
                signal: "SIGKILL",
              })
            }

            proc.kill("SIGKILL")
            // Remove all event handlers to suppress late data/exit callbacks
            ;(
              proc as unknown as { removeAllListeners?: () => void }
            ).removeAllListeners?.()
          } catch {
            // Process may have already exited
          }
        }),
      )
      proc.kill()
    }
    await Promise.all(waits)
  }

  writeToSession(sessionId: string, data: string): void {
    const proc = this.sessions.get(sessionId)
    if (!proc) throw new Error(`Session not found: ${sessionId}`)
    proc.write(data)
  }

  resizeSession(sessionId: string, cols: number, rows: number): void {
    this.sessions.get(sessionId)?.resize(cols, rows)
  }

  closeSession(sessionId: string): void {
    const proc = this.sessions.get(sessionId)
    if (!proc) throw new Error(`Session not found: ${sessionId}`)
    proc.kill()
    this.sessions.delete(sessionId)
  }

  listSessions(): string[] {
    return [...this.sessions.keys()]
  }

  destroyAll(): void {
    for (const [id, proc] of this.sessions) {
      proc.kill()
      this.sessions.delete(id)
    }
  }

  private wire(sessionId: string, proc: IPty, workspaceId?: string): void {
    this.sessions.set(sessionId, proc)
    if (workspaceId) {
      let bucket = this.sessionsByWorkspace.get(workspaceId)
      if (!bucket) {
        bucket = new Set()
        this.sessionsByWorkspace.set(workspaceId, bucket)
      }
      bucket.add(sessionId)
    }

    proc.onData((data) => {
      this.send("terminal:output", {
        sessionId,
        data: Array.from(new TextEncoder().encode(data)),
      })
    })

    proc.onExit(({ exitCode, signal }) => {
      this.sessions.delete(sessionId)
      if (workspaceId) {
        const bucket = this.sessionsByWorkspace.get(workspaceId)
        if (bucket) {
          bucket.delete(sessionId)
          if (bucket.size === 0) this.sessionsByWorkspace.delete(workspaceId)
        }
      }
      this.send("terminal:exit", { sessionId, exitCode, signal })
    })
  }

  private send(channel: string, payload: unknown): void {
    const win = this.deps.getMainWindow()
    if (win && !win.isDestroyed()) {
      win.webContents.send(channel, payload)
    }
  }
}
