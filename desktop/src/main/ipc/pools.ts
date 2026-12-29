import { ipcMain } from "electron"
import { type PoolList, validPoolName } from "../../shared/pools.js"
import type { IpcDependencies } from "./dependencies.js"

export function registerPoolIpc({ cli }: IpcDependencies): void {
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
