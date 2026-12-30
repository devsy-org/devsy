import { ipcMain } from "electron"
import {
  type PoolList,
  type PoolSession,
  validPoolName,
  validRequestId,
} from "../../shared/pools.js"
import type { IpcDependencies } from "./dependencies.js"

export function registerPoolIpc({ cli }: IpcDependencies): void {
  ipcMain.handle(
    "pool_status_by_request",
    async (
      _event,
      { pool, requestId }: { pool: unknown; requestId: unknown },
    ) => {
      if (
        process.platform !== "linux" ||
        !validPoolName(pool) ||
        !validRequestId(requestId)
      )
        throw new Error("Enter a valid pool name and request ID.")
      const session = await cli.run<PoolSession>(
        ["pool", "status", pool, `--request-id=${requestId}`],
        {
          signal: AbortSignal.timeout(15_000),
        },
      )
      if (
        !session ||
        session.pool !== pool ||
        typeof session.id !== "string" ||
        typeof session.state !== "string" ||
        typeof session.created !== "string"
      )
        throw new Error("Devsy did not return a session for this pool.")
      return session
    },
  )
  ipcMain.handle("pool_list", async (_event, { pool }: { pool: unknown }) => {
    if (process.platform !== "linux" || !validPoolName(pool))
      throw new Error("Enter a valid local Linux pool name.")
    const list = await cli.run<PoolList>(["pool", "list", pool], {
      signal: AbortSignal.timeout(15_000),
    })
    if (
      !Array.isArray(list?.sessions) ||
      list.sessions.some((session) => session.pool !== pool)
    )
      throw new Error("Devsy did not return a session list for this pool.")
    return list
  })
}
