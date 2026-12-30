import { ipcMain } from "electron"
import {
  type EvidenceRequest,
  type EvidenceResult,
  evidenceResult,
} from "../../shared/evidence.js"
import type { IpcDependencies } from "./dependencies.js"

export function registerEvidenceIpc({ cli }: IpcDependencies): void {
  ipcMain.handle(
    "evidence_verify",
    async (_event, request: EvidenceRequest): Promise<EvidenceResult> => {
      if (
        !request ||
        typeof request.repository !== "string" ||
        !request.repository ||
        typeof request.goalId !== "string" ||
        !request.goalId ||
        typeof request.commit !== "string" ||
        (request.commit !== "" &&
          !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(request.commit))
      )
        throw new Error("Invalid verification request")
      const args = [
        "agent",
        "verify",
        `--from-git=${request.goalId}`,
        "--require-delivered",
        "--result-format=json",
      ]
      if (request.commit) args.push(`--require-commit=${request.commit}`)
      args.push("--", request.repository)
      const { promise, resolve, reject } =
        Promise.withResolvers<EvidenceResult>()
      const lines: string[] = []
      void cli
        .runStreaming(
          args,
          (line, stream) => {
            if (stream === "stdout") lines.push(line)
          },
          (code) => {
            try {
              resolve(evidenceResult(lines.join("\n"), code, request))
            } catch {
              reject(new Error("Verification could not be completed"))
            }
          },
        )
        .catch(reject)
      return promise
    },
  )
}
