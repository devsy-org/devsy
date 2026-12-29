export interface PoolSession {
  id: string
  pool: string
  state: string
  created: string
  end_reason?: string
  exit_code?: number
}

export interface PoolList {
  sessions: PoolSession[]
  truncated: boolean
}

export function validPoolName(value: unknown): value is string {
  return (
    typeof value === "string" &&
    value.length <= 32 &&
    /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(value)
  )
}
