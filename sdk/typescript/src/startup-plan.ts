import type { CallOptions } from "./client.ts"

export interface WorkspaceStartupPlanOptions extends CallOptions {
  config?: string
}

export interface StartupHostRequirements {
  cpus?: number
  memory?: string
  storage?: string
  gpu?: string
}

export interface StartupPlanStep {
  name: string
  location: "host" | "container"
  declared: boolean
  beforeConnection: boolean
}

export interface StartupPlan {
  source: "compose" | "dockerfile" | "image" | "unspecified"
  hostRequirements: StartupHostRequirements
  privileged: boolean
  capabilities: string[]
  mountKinds: string[]
  lifecycle: StartupPlanStep[]
  waitFor: string
  otherAccessDeclared: boolean
}

const phases = [
  "initializeCommand",
  "onCreateCommand",
  "updateContentCommand",
  "postCreateCommand",
  "postStartCommand",
  "postAttachCommand",
]
const invalidPlan = "devsy: invalid workspace startup plan"

export function startupPlanArgs(folder: string, config?: string): string[] {
  if (typeof folder !== "string" || !folder.trim()) {
    throw new Error("a workspace folder is required")
  }
  const args = ["config", "plan", `--workspace-folder=${folder}`]
  if (config) args.push(`--config=${config}`)
  return args
}

export function parseStartupPlan(out: string): StartupPlan {
  let value: unknown
  try {
    value = JSON.parse(out)
  } catch {
    throw new Error(invalidPlan)
  }
  const {
    source,
    hostRequirements,
    privileged,
    capabilities,
    mountKinds,
    lifecycle,
    waitFor,
    otherAccessDeclared,
  } = fields(value)
  if (!validSource(source) || typeof waitFor !== "string") {
    throw new Error(invalidPlan)
  }
  return {
    source,
    hostRequirements: readHost(fields(hostRequirements)),
    privileged: boolean(privileged),
    capabilities: strings(capabilities),
    mountKinds: strings(mountKinds),
    lifecycle: readSteps(lifecycle, phases.indexOf(waitFor)),
    waitFor,
    otherAccessDeclared: boolean(otherAccessDeclared),
  }
}

function validSource(value: unknown): value is StartupPlan["source"] {
  return (
    value === "compose" ||
    value === "dockerfile" ||
    value === "image" ||
    value === "unspecified"
  )
}

function fields(value: unknown): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new Error(invalidPlan)
  }
  return value as Record<string, unknown>
}

function readHost(fields: Record<string, unknown>): StartupHostRequirements {
  const { cpus } = fields
  const host: StartupHostRequirements = {}
  if (cpus !== undefined) {
    if (typeof cpus !== "number" || !Number.isSafeInteger(cpus))
      throw new Error(invalidPlan)
    host.cpus = cpus
  }
  for (const name of ["memory", "storage", "gpu"] as const) {
    const value = fields[name]
    if (value === undefined) continue
    if (typeof value !== "string") throw new Error(invalidPlan)
    host[name] = value
  }
  return host
}

function strings(value: unknown): string[] {
  if (
    !Array.isArray(value) ||
    !value.every((item) => typeof item === "string")
  ) {
    throw new Error(invalidPlan)
  }
  return value
}

function boolean(value: unknown): boolean {
  if (typeof value !== "boolean") throw new Error(invalidPlan)
  return value
}

function readSteps(value: unknown, boundary: number): StartupPlanStep[] {
  if (boundary < 0 || !Array.isArray(value) || value.length !== phases.length) {
    throw new Error(invalidPlan)
  }
  return value.map((entry, index) => readStep(fields(entry), index, boundary))
}

function readStep(
  step: Record<string, unknown>,
  index: number,
  boundary: number,
): StartupPlanStep {
  const name = phases[index]
  const location = index === 0 ? "host" : "container"
  const beforeConnection = boolean(step.beforeConnection)
  if (
    step.name !== name ||
    step.location !== location ||
    beforeConnection !== index <= boundary
  ) {
    throw new Error(invalidPlan)
  }
  return { name, location, declared: boolean(step.declared), beforeConnection }
}
