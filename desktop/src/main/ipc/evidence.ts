import { execFile } from "node:child_process"
import { devNull } from "node:os"
import { dirname, isAbsolute, normalize } from "node:path"
import { promisify } from "node:util"
import { dialog, ipcMain, type WebFrameMain } from "electron"
import type { CLIError } from "../../shared/cli-error.js"
import {
  type EvidenceBundleResult,
  type EvidenceDiscovery,
  type EvidenceRequest,
  type EvidenceResult,
  evidenceResult,
  isFullEvidenceCommit,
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
        GIT_CONFIG_GLOBAL: process.platform === "win32" ? "NUL" : devNull,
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

interface Verification {
  request: EvidenceRequest
  exportable: boolean
  saving: boolean
}

function runEvidenceCommand<T>(
  cli: IpcDependencies["cli"],
  args: string[],
  parse: (stdout: string, code: number, error?: CLIError) => T,
): Promise<T> {
  const { promise, resolve, reject } = Promise.withResolvers<T>()
  const lines: string[] = []
  void cli
    .runStreaming(
      args,
      (line, stream) => {
        if (stream === "stdout") lines.push(line)
      },
      (code, error) => {
        try {
          resolve(parse(lines.join("\n"), code, error))
        } catch (error) {
          reject(error)
        }
      },
    )
    .catch(reject)
  return promise
}

function verifyEvidence(
  cli: IpcDependencies["cli"],
  request: EvidenceRequest,
): Promise<EvidenceResult> {
  const args = [
    "agent",
    "verify",
    `--from-git=${request.goalId}`,
    "--require-delivered",
    "--result-format=json",
  ]
  if (request.commit) args.push(`--require-commit=${request.commit}`)
  args.push("--", request.repository)
  return runEvidenceCommand(cli, args, (stdout, code) =>
    evidenceResult(stdout, code, request),
  ).catch(() => {
    throw new Error("Verification could not be completed")
  })
}

function bundleEvidence(
  cli: IpcDependencies["cli"],
  request: EvidenceRequest,
  path: string,
): Promise<EvidenceBundleResult> {
  return runEvidenceCommand(
    cli,
    [
      "agent",
      "bundle",
      `--require-commit=${request.commit}`,
      `--output=${path}`,
      "--result-format=json",
      "--",
      request.repository,
      request.goalId,
    ],
    (stdout, code, error) => {
      if (code !== 0 && error?.code === "bundle_shallow_clone")
        return { status: "shallow" }
      if (code !== 0) throw new Error("Bundle command failed")
      const reply = JSON.parse(stdout) as Record<string, unknown> | null
      if (
        reply?.id !== request.goalId ||
        reply.commit !== request.commit ||
        reply.path !== path
      )
        throw new Error("Unexpected bundle result")
      return { status: "saved", path }
    },
  )
}

function validRequest(request: EvidenceRequest): boolean {
  return Boolean(
    request &&
      typeof request.repository === "string" &&
      request.repository &&
      typeof request.goalId === "string" &&
      request.goalId &&
      typeof request.commit === "string" &&
      (request.commit === "" || isFullEvidenceCommit(request.commit)),
  )
}

function chooseBundlePath(getMainWindow: IpcDependencies["getMainWindow"]) {
  const options = {
    title: "Save private bundle",
    defaultPath: "delivery.bundle",
    filters: [{ name: "Git bundle", extensions: ["bundle"] }],
  }
  const window = getMainWindow()
  return window
    ? dialog.showSaveDialog(window, options)
    : dialog.showSaveDialog(options)
}

async function saveBundle(
  deps: IpcDependencies,
  current: () => Verification | undefined,
  request: EvidenceRequest,
): Promise<EvidenceBundleResult> {
  const checked = current()
  if (
    !checked?.exportable ||
    checked.saving ||
    checked.request.repository !== request?.repository ||
    checked.request.goalId !== request.goalId ||
    checked.request.commit !== request.commit
  )
    throw new Error(
      "Verify delivery with the required full commit before saving",
    )

  checked.saving = true
  try {
    const picked = await chooseBundlePath(deps.getMainWindow)
    if (current() !== checked || picked.canceled || !picked.filePath)
      return { status: "canceled" }
    if (!isAbsolute(picked.filePath))
      throw new Error("Invalid bundle destination")
    return await bundleEvidence(
      deps.cli,
      checked.request,
      normalize(picked.filePath),
    )
  } catch {
    throw new Error("Could not save the private bundle")
  } finally {
    checked.saving = false
  }
}

export function registerEvidenceIpc(deps: IpcDependencies): void {
  const verifications = new WeakMap<WebFrameMain, Verification>()
  ipcMain.handle("evidence_discover", async (_event, request) =>
    discoverEvidence(request?.repository),
  )
  ipcMain.handle("evidence_clear", ({ senderFrame }) => {
    if (senderFrame) verifications.delete(senderFrame)
  })
  ipcMain.handle(
    "evidence_verify",
    async ({ senderFrame }, request: EvidenceRequest) => {
      if (!senderFrame) throw new Error("Invalid verification request")
      if (!validRequest(request)) {
        verifications.delete(senderFrame)
        throw new Error("Invalid verification request")
      }
      const checked: Verification = {
        request,
        exportable: false,
        saving: false,
      }
      verifications.set(senderFrame, checked)
      const result = await verifyEvidence(deps.cli, request)
      checked.exportable =
        result.status === "delivered" &&
        isFullEvidenceCommit(request.commit) &&
        isAbsolute(request.repository)
      return result
    },
  )
  ipcMain.handle("evidence_bundle", (event, request: EvidenceRequest) =>
    saveBundle(
      deps,
      () => {
        const frame = event.senderFrame
        return frame ? verifications.get(frame) : undefined
      },
      request,
    ),
  )
}
