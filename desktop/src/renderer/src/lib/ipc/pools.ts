import type { PoolSession } from "$shared/pools.js"
import { invoke } from "./bridge.js"

export function poolStatusByRequest(
  pool: string,
  requestId: string,
): Promise<PoolSession> {
  return invoke<PoolSession>("pool_status_by_request", { pool, requestId })
}
