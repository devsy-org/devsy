import { execFile } from "node:child_process"
import { devNull } from "node:os"
import { dirname, isAbsolute } from "node:path"
import { promisify } from "node:util"
import { ipcMain } from "electron"
import {
  type EvidenceDiscovery,
  type EvidenceRequest,
  type EvidenceResult,
  evidenceResult,
} from "../../shared/evidence.js"
import type { IpcDependencies } from "./dependencies.js"

const runGit = promisify(execFile)
const evidenceRef =
  /^refs\/devsy\/goals\/([a-z0-9][a-z0-9._-]{0,62})\/evidence$/

function goalIds(stdout: string): string[] {
  const ids: string[] = []
  for (const ref of stdout.split("\n")) {
    const id = evidenceRef.exec(ref)?.[1]
    if (
      id &&
      id !== "target" &&
      !id.includes("..") &&
      !/\.(?:lock|json)?$/.test(id)
    )
      ids.push(id)
  }
  return ids
}

async function discoverEvidence(
  repository: unknown,
): Promise<EvidenceDiscovery> {
  if (
    typeof repository !== "string" ||
    !isAbsolute(repository) ||
    repository.includes("\0")
  )
    throw new Error("Invalid repository folder")

  const env = Object.fromEntries(
    Object.entries(process.env).filter(([name]) => !/^git_/i.test(name)),
  )
  const { stdout } = await runGit(
    "git",
    [
      "for-each-ref",
      "--format=%(refname)",
      "--sort=refname",
      "refs/devsy/goals/*/evidence",
    ],
    {
      cwd: repository,
      env: {
        ...env,
        GIT_CEILING_DIRECTORIES: dirname(repository),
        GIT_CONFIG_GLOBAL: devNull,
        GIT_CONFIG_NOSYSTEM: "1",
        GIT_NO_LAZY_FETCH: "1",
        GIT_ALLOW_PROTOCOL: "",
        GIT_OPTIONAL_LOCKS: "0",
      },
      timeout: 5_000,
      maxBuffer: 256 * 1024,
      windowsHide: true,
    },
  ).catch(() => {
    throw new Error("Could not list local evidence")
  })
  return { goalIds: goalIds(stdout) }
}

export function registerEvidenceIpc({ cli }: IpcDependencies): void {
  ipcMain.handle("evidence_discover", async (_event, request) =>
    discoverEvidence(request?.repository),
  )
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
