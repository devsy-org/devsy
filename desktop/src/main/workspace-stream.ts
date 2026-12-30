import type { ChildProcess } from "node:child_process"
import { createInterface } from "node:readline"
import type { AgentTask } from "../shared/agent-tasks.js"

const RETRY_FIRST_MS = 1000
const RETRY_MAX_MS = 300_000

export type ReportedTask = AgentTask & { unreachable?: string }

export interface StreamedWorkspace {
  id: string
  context: string
  state?: string
  statusError?: string
}

export type StreamEvent =
  | { kind: "workspace"; workspace: StreamedWorkspace }
  | { kind: "workspaceRemoved"; id: string; context: string }
  | {
      kind: "agentTasks"
      workspace: string
      context: string
      tasks: ReportedTask[]
    }
  | { kind: "synced" }

export interface StreamHandlers {
  event: (event: StreamEvent) => void
  down: () => void
}

export function parseStreamEvent(line: string): StreamEvent | undefined {
  let value: unknown
  try {
    value = JSON.parse(line)
  } catch {
    return undefined
  }
  if (value === null || typeof value !== "object") return undefined
  const event = value as Partial<{
    kind: string
    schemaVersion: number
    id: unknown
    context: unknown
    tasks: unknown
    workspace: unknown
  }>
  if (event.schemaVersion !== 1) return undefined
  switch (event.kind) {
    case "synced":
      return { kind: "synced" }
    case "workspaceRemoved":
      return typeof event.id === "string" && typeof event.context === "string"
        ? (value as StreamEvent)
        : undefined
    case "agentTasks":
      return typeof event.workspace === "string" &&
        typeof event.context === "string" &&
        Array.isArray(event.tasks)
        ? (value as StreamEvent)
        : undefined
    case "workspace": {
      const workspace = event.workspace as
        | Partial<StreamedWorkspace>
        | undefined
      return typeof workspace?.id === "string" &&
        typeof workspace.context === "string"
        ? (value as StreamEvent)
        : undefined
    }
    default:
      return undefined
  }
}

export class WorkspaceStream {
  private child: ChildProcess | undefined
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private retryMs = RETRY_FIRST_MS
  private stopped = true

  constructor(
    private spawnStream: () => ChildProcess,
    private handlers: StreamHandlers,
  ) {}

  start(): void {
    this.stopped = false
    this.connect()
  }

  stop(): void {
    this.stopped = true
    clearTimeout(this.retryTimer)
    this.child?.kill("SIGTERM")
    this.child = undefined
  }

  restart(): void {
    if (this.stopped) return
    this.stop()
    this.handlers.down()
    this.retryMs = RETRY_FIRST_MS
    this.start()
  }

  private connect(): void {
    const child = this.spawnStream()
    this.child = child
    let ended = false
    const end = (): void => {
      if (ended || this.child !== child) return
      ended = true
      this.child = undefined
      this.handlers.down()
      this.retryTimer = setTimeout(() => this.connect(), this.retryMs)
      this.retryMs = Math.min(RETRY_MAX_MS, this.retryMs * 2)
    }
    child.on("error", end)
    child.on("close", end)
    child.stderr?.resume()
    child.stdin?.on("error", () => {})
    if (!child.stdout) return
    createInterface({ input: child.stdout }).on("line", (line) => {
      if (this.child !== child) return
      const event = parseStreamEvent(line)
      if (!event) return
      if (event.kind === "synced") this.retryMs = RETRY_FIRST_MS
      this.handlers.event(event)
    })
  }
}
