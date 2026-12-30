export interface StartupPlanRequest {
  folder: string
  config?: string
}

export interface StartupPlan {
  source: string
  hostRequirements: {
    cpus?: number
    memory?: string
    storage?: string
    gpu?: string
  }
  privileged: boolean
  capabilities: string[]
  mountKinds: string[]
  otherAccessDeclared: boolean
  waitFor: string
  lifecycle: Array<{
    name: string
    location: string
    declared: boolean
    beforeConnection: boolean
  }>
}
