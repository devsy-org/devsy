import { execFile } from "node:child_process"
import type { WslSnapshot, WslWorkspace } from "../shared/wsl.js"
import { withTelemetryOptOut } from "./telemetry-env.js"
import { normalizeWorkspaceStatus } from "./workspace-status.js"

export interface WslTarget {
  distribution: string
  devsyPath: string
}

const LIST_TIMEOUT_MS = 60_000
const STATUS_TIMEOUT_MS = 30_000
const STATUS_CONCURRENCY = 4
const MAX_OUTPUT_BYTES = 16 * 1024 * 1024
const MAX_MESSAGE_LENGTH = 300
const FORWARDED_VARS = [
  "DEVSY_UI",
  "DEVSY_DISABLE_TELEMETRY",
  "DO_NOT_TRACK",
] as const

export function wslArgs(target: WslTarget, args: string[]): string[] {
  const distribution = target.distribution
    ? ["--distribution", target.distribution]
    : []
  return [
    ...distribution,
    "--exec",
    "sh",
    "-lc",
    'exec "$0" "$@"',
    target.devsyPath || "devsy",
    ...args,
  ]
}

export function wslEnv(base: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const env = withTelemetryOptOut({ ...base, DEVSY_UI: "true" })
  const forwarded = FORWARDED_VARS.filter((name) => env[name] !== undefined)
  const inherited = (env.WSLENV ?? "").split(":").filter(Boolean)
  const owned = new Set<string>(forwarded)
  env.WSLENV = [
    ...inherited.filter((entry) => !owned.has(entry.split("/")[0])),
    ...forwarded.map((name) => `${name}/u`),
  ].join(":")
  env.WSL_UTF8 = "1"
  return env
}

interface ExecFailure extends Error {
  code?: number | string
  killed?: boolean
  stdout?: string
  stderr?: string
}

function runInWsl(
  target: WslTarget,
  args: string[],
  timeout: number,
): Promise<string> {
  return new Promise((resolve, reject) => {
    execFile(
      "wsl.exe",
      wslArgs(target, args),
      {
        env: wslEnv(process.env),
        timeout,
        maxBuffer: MAX_OUTPUT_BYTES,
        windowsHide: true,
      },
      (error, stdout, stderr) => {
        if (error) reject(Object.assign(error, { stdout, stderr }))
        else resolve(stdout)
      },
    )
  })
}

function lastLine(text: string): string {
  const lines = text.split(/\r?\n/).filter((line) => line.trim())
  const line = lines.at(-1)?.trim() ?? ""
  try {
    const parsed = JSON.parse(line) as { message?: string; msg?: string }
    return parsed.message ?? parsed.msg ?? line
  } catch {
    return line
  }
}

export function wslErrorMessage(error: unknown): string {
  const failure = error as ExecFailure
  if (failure.code === "ENOENT") return "WSL is not installed on this computer."
  if (failure.killed) return "WSL did not answer in time."
  if (failure.code === 127)
    return "Devsy was not found in WSL. Install it in your distribution, or enter its full path in Settings."
  const detail =
    lastLine(failure.stderr ?? "") || lastLine(failure.stdout ?? "")
  return (detail || failure.message || "WSL command failed.").slice(
    0,
    MAX_MESSAGE_LENGTH,
  )
}

interface ListedWorkspace {
  id?: string
  displayName?: string
  effectiveDisplayName?: string
  provider?: { name?: string }
  source?: {
    gitRepository?: string
    localFolder?: string
    image?: string
    container?: string
  }
  lastUsed?: string
}

function toWslWorkspace(entry: ListedWorkspace): WslWorkspace {
  const source = entry.source ?? {}
  return {
    id: entry.id ?? "",
    label: entry.effectiveDisplayName || entry.displayName || entry.id || "",
    source:
      source.gitRepository ??
      source.localFolder ??
      source.image ??
      source.container ??
      "",
    provider: entry.provider?.name ?? "",
    lastUsed: entry.lastUsed,
  }
}

export function parseWslList(stdout: string): WslWorkspace[] {
  const start = stdout.search(/^(\[|null\s*$)/m)
  if (start === -1) throw new Error("Devsy in WSL returned no workspace list.")
  const listed = JSON.parse(stdout.slice(start)) as ListedWorkspace[] | null
  return (listed ?? []).map(toWslWorkspace).filter((ws) => ws.id)
}

async function readStatus(
  target: WslTarget,
  id: string,
): Promise<string | undefined> {
  try {
    const stdout = await runInWsl(
      target,
      [
        "workspace",
        "status",
        id,
        "--result-format",
        "json",
        "--timeout",
        "15s",
      ],
      STATUS_TIMEOUT_MS,
    )
    return normalizeWorkspaceStatus(stdout.slice(stdout.search(/^\{/m)))
  } catch {
    return undefined
  }
}

async function addStatuses(
  target: WslTarget,
  workspaces: WslWorkspace[],
): Promise<void> {
  let next = 0
  const worker = async (): Promise<void> => {
    while (next < workspaces.length) {
      const workspace = workspaces[next++]
      workspace.status = await readStatus(target, workspace.id)
    }
  }
  await Promise.all(
    Array.from(
      { length: Math.min(STATUS_CONCURRENCY, workspaces.length) },
      worker,
    ),
  )
}

export async function listWslWorkspaces(
  target: WslTarget,
): Promise<WslSnapshot> {
  try {
    const stdout = await runInWsl(
      target,
      ["workspace", "list", "--skip-platform", "--result-format", "json"],
      LIST_TIMEOUT_MS,
    )
    const workspaces = parseWslList(stdout)
    await addStatuses(target, workspaces)
    return { state: "ok", workspaces }
  } catch (error) {
    return { state: "error", message: wslErrorMessage(error) }
  }
}
