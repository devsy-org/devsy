import type { CallOptions } from "./client.ts"

export type AgentInboxGroup = "waiting" | "review" | "working"

export interface AgentInboxOptions extends CallOptions {
  workspace?: string
  group?: AgentInboxGroup
}

export interface AgentInboxItem {
  group: AgentInboxGroup
  workspace: string
  name: string
  status: string
  task: string
  turn: number
  files: number
  added: number
  removed: number
  agent?: string
  question?: string
  questionId?: string
  options?: string[]
  error?: string
}

export interface AgentInboxResult {
  items: AgentInboxItem[]
  unreachable: string[]
}

export function inboxArgs({ workspace, group }: AgentInboxOptions): string[] {
  const args = ["inbox"]
  if (group !== undefined) args.push(`--group=${group}`)
  if (workspace !== undefined) args.push("--", workspace)
  return args
}

const invalidInbox = "devsy: invalid agent inbox result"

export function parseAgentInbox(out: string): AgentInboxResult {
  let value: unknown
  try {
    value = JSON.parse(out)
  } catch (cause) {
    throw new Error(invalidInbox, { cause })
  }
  if (!isInboxResult(value)) throw new Error(invalidInbox)
  return value
}

function isInboxResult(value: unknown): value is AgentInboxResult {
  if (typeof value !== "object" || value === null) return false
  const { items, unreachable } = value as Partial<AgentInboxResult>
  return (
    Array.isArray(items) &&
    items.every(isInboxItem) &&
    isStringList(unreachable)
  )
}

const stringFields = ["workspace", "name", "status", "task"] as const
const integerFields = ["turn", "files", "added", "removed"] as const
const optionalFields = ["agent", "question", "questionId", "error"] as const

function isInboxItem(value: unknown): value is AgentInboxItem {
  if (typeof value !== "object" || value === null) return false
  const item = value as Partial<AgentInboxItem>
  const { group, options } = item
  return (
    (group === "waiting" || group === "review" || group === "working") &&
    stringFields.every((key) => isString(item[key])) &&
    integerFields.every((key) => Number.isSafeInteger(item[key])) &&
    optionalFields.every(
      (key) => item[key] === undefined || isString(item[key]),
    ) &&
    (options === undefined || isStringList(options))
  )
}

function isStringList(value: unknown): value is string[] {
  return Array.isArray(value) && value.every(isString)
}

function isString(value: unknown): value is string {
  return typeof value === "string"
}
