import { ipcMain } from "electron"
import {
  type AgentTaskStartRequest,
  OWN_WAITING_EXIT,
} from "../../shared/agent-tasks.js"
import { validateRunExportRequest } from "../../shared/workspace-logs.js"
import { workspaceJobBusy } from "../../shared/workspace-operation.js"
import type { AgentTaskMonitor } from "../agent-tasks.js"
import { trackEvent } from "../analytics.js"
import type { CliRunner } from "../cli.js"
import type { DaemonState } from "../state.js"
import type { WorkspaceJobs } from "../workspace-jobs.js"

const WORKSPACE = /^[a-zA-Z0-9][a-zA-Z0-9._-]*$/
const TASK = /^[a-z0-9][a-z0-9-]{0,39}$/

function checked(value: unknown, pattern: RegExp): string {
  if (typeof value !== "string" || !pattern.test(value))
    throw new Error("That name is not valid.")
  return value
}

interface Target {
  workspace: string
  name: string
}

const OUTPUT_MAX_BYTES = 8 * 1024 * 1024
const OUTPUT_LINES = 200

export function registerAgentTaskIpc(
  cli: CliRunner,
  monitor: AgentTaskMonitor,
  state: DaemonState,
  jobs: WorkspaceJobs,
): void {
  const target = (args: Target): [string, string] => [
    checked(args.workspace, WORKSPACE),
    checked(args.name, TASK),
  ]
  const after = async (work: Promise<unknown>): Promise<void> => {
    try {
      await work
    } finally {
      await monitor.refresh()
    }
  }

  ipcMain.handle("agent_task_list", () => monitor.snapshot())

  ipcMain.handle("agent_task_refresh", () => monitor.refresh())

  ipcMain.handle(
    "agent_task_start",
    async (_event, request: AgentTaskStartRequest) => {
      const [workspace, name] = target(request)
      const setup =
        request.setup === undefined
          ? undefined
          : validateRunExportRequest(request.setup)
      if (setup) {
        const current = state
          .workspaceList()
          .find((entry) => entry.id === workspace)
        if (
          !setup.workspaceUid ||
          !current ||
          current.uid !== setup.workspaceUid ||
          current.statusError ||
          (current.context ?? "default") !== setup.context ||
          state.currentContext() !== setup.context ||
          current.status?.toLowerCase() !== "running" ||
          workspaceJobBusy(jobs.get(workspace))
        )
          throw new Error(
            "The workspace or context changed. Check the workspace and select a setup run again.",
          )
      }
      trackEvent("agent_task_start", {})
      await after(
        cli.runRaw(
          [
            "agent",
            "start",
            workspace,
            `--name=${name}`,
            `--task=${request.task}`,
            `--agent=${request.agent}`,
            ...(setup
              ? ["--context", setup.context, `--require-setup=${setup.runId}`]
              : []),
            ...(request.agent.includes("=")
              ? [`--waiting-exit=${OWN_WAITING_EXIT}`]
              : []),
          ],
          setup ? { allowUnlockPrompt: false } : undefined,
        ),
      )
    },
  )

  ipcMain.handle(
    "agent_task_answer",
    async (_event, args: Target & { text: string; questionId?: string }) => {
      const [workspace, name] = target(args)
      await after(
        cli.runRaw([
          "agent",
          "answer",
          `--name=${name}`,
          ...(args.questionId ? [`--question-id=${args.questionId}`] : []),
          "--",
          workspace,
          args.text,
        ]),
      )
    },
  )

  ipcMain.handle("agent_task_resume", async (_event, args: Target) => {
    const [workspace, name] = target(args)
    await after(cli.runRaw(["agent", "resume", workspace, `--name=${name}`]))
  })

  ipcMain.handle("agent_task_stop", async (_event, args: Target) => {
    const [workspace, name] = target(args)
    await after(cli.runRaw(["agent", "stop", workspace, name]))
  })

  ipcMain.handle(
    "agent_task_discard",
    async (_event, args: Target & { reviewId: string }) => {
      const [workspace, name] = target(args)
      if (typeof args.reviewId !== "string" || !args.reviewId.trim())
        throw new Error("Review the complete changes before discarding them.")
      await after(
        cli.runRaw([
          "agent",
          "discard",
          workspace,
          name,
          `--review-id=${args.reviewId}`,
        ]),
      )
    },
  )

  ipcMain.handle(
    "agent_task_keep",
    async (_event, args: Target & { reviewId: string }) => {
      const [workspace, name] = target(args)
      if (typeof args.reviewId !== "string" || !args.reviewId.trim())
        throw new Error("Review the complete changes before keeping them.")
      await after(
        cli.runRaw([
          "agent",
          "keep",
          workspace,
          name,
          `--review-id=${args.reviewId}`,
        ]),
      )
    },
  )

  ipcMain.handle("agent_task_output", async (_event, args: Target) => {
    const [workspace, name] = target(args)
    const log = await cli.runRaw(
      ["agent", "logs", workspace, name, `--tail=${OUTPUT_LINES}`],
      { maxBuffer: OUTPUT_MAX_BYTES },
    )
    return log.trimEnd()
  })

  ipcMain.handle("agent_task_review", (_event, args: Target) => {
    const [workspace, name] = target(args)
    return cli.run([
      "agent",
      "review",
      workspace,
      name,
      "--result-format",
      "json",
    ])
  })
}
