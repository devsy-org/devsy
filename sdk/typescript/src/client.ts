import { createReadStream } from "node:fs"
import { stat } from "node:fs/promises"
import { resolve } from "node:path"
import { Readable } from "node:stream"
import { DevsyError, ErrorCode, ExitError } from "./errors.ts"
import {
  type AgentInboxOptions,
  type AgentInboxResult,
  inboxArgs,
  parseAgentInbox,
} from "./inbox.ts"
import {
  type Input,
  type Invocation,
  lastEnvelope,
  run,
  type Sink,
} from "./process.ts"
import {
  parseSetupVerdict,
  type SetupStatusOptions,
  type SetupVerdict,
  setupStatusArgs,
} from "./setup.ts"
import {
  parseStartupPlan,
  type StartupPlan,
  startupPlanArgs,
  type WorkspaceStartupPlanOptions,
} from "./startup-plan.ts"
import { pack, type Received, receive } from "./tar.ts"

export interface ClientOptions {
  binary?: string
  home?: string
  context?: string
  env?: Record<string, string>
  shareHostCredentials?: boolean
}

export interface CallOptions {
  signal?: AbortSignal
}

export interface PoolWaitOptions extends CallOptions {
  timeoutMs?: number
}

export interface UpOptions extends CallOptions {
  log?: Sink
  trustSource?: boolean
}

export interface CreateOptions extends UpOptions {
  name: string
  source: string
  provider?: string
  devcontainer?: string
  machineProfile?: string
  env?: Record<string, string>
  expiresAfterSeconds?: number
  deleteOnExpiry?: boolean
}

export interface ForkOptions extends CallOptions {
  source: string
  id: string
  provider: string
  folder: string
  commit: string
}

export interface ForkResult {
  id: string
  provider: string
  folder: string
  commit: string
}

export interface DeleteOptions extends CallOptions {
  force?: boolean
}

export interface ExecOptions extends CallOptions {
  cwd?: string
  env?: Record<string, string>
  stdin?: Input
  stdout?: Sink
  stderr?: Sink
}

export interface Workspace {
  name: string
  containerId: string
  user: string
  folder: string
  runId?: string
}

export interface Summary {
  name: string
  provider: string
  created: Date
  lastUsed: Date
}

export type State =
  | "Running"
  | "Stopped"
  | "Busy"
  | "NotFound"
  | "Provisioning"
  | "Failed"

export interface GoalVerification {
  id: string
  outcome: string
  matches: boolean
  problems: string[]
}

export interface GoalRefOptions extends CallOptions {
  requireCommit?: string
  requireDelivered?: boolean
}

export interface GoalRefVerification extends GoalVerification {
  requirementsMet: boolean
}

export interface PoolSession {
  id: string
  pool: string
  state: string
  created: Date
  updated: Date
  reason?: string
  endReason?: string
  endedAt?: Date
  exitCode?: number
}

export interface PoolSessionList {
  sessions: PoolSession[]
  truncated: boolean
}

interface PoolRecord {
  id: string
  pool: string
  state: string
  created: string
  updated: string
  reason?: string
  end_reason?: string
  ended_at?: string
  exit_code?: number
}

export interface AgentTask {
  workspace: string
  name: string
  agent?: string
  status: string
  task?: string
  question?: string
  questionId?: string
  options?: string[]
  lastOutput?: string
  error?: string
  files?: number
  added?: number
  removed?: number
  kept?: boolean
  keptBranch?: string
  keptCommit?: string
  deliveredTo?: string
  unreachable?: string
  turn?: number
  exitCode?: number
}

export interface AgentDiscardReceipt {
  workspace: string
  name: string
  discarded: boolean
}

export interface AgentDiscardReviewedOptions extends CallOptions {
  name: string
  reviewId: string
}

export interface AgentReviewState {
  name: string
  status: string
  turn?: number
  exitCode?: number
}

export interface AgentReview {
  state: AgentReviewState
  id?: string
  diff: string
}

export interface AgentSetupOptions {
  runId: string
  timeoutMs?: number
}

export interface AgentStartOptions extends CallOptions {
  workspace: string
  task: string
  agent: string
  name?: string
  passEnv?: string[]
  timeoutSeconds?: number
  replace?: boolean
  waitingExit?: number
  loginExit?: number
  log?: Sink
  setup?: AgentSetupOptions
}

export interface AgentAnswerOptions extends CallOptions {
  questionId?: string
  name?: string
  passEnv?: string[]
}

export interface AgentKeepOptions extends CallOptions {
  name?: string
  branch?: string
  source?: string
}

export interface AgentKeepReviewedOptions extends AgentKeepOptions {
  name: string
  reviewId: string
}

export interface CompareOptions extends CallOptions {
  name: string
  source: string
  task: string
  agents: string[]
  tries?: number
  waitingExit?: number
  loginExit?: number
  testCommand?: string
  setupCommand?: string
  passEnv?: string[]
  secrets?: string[]
  parallel?: number
  timeoutSeconds?: number
  includeUncommitted?: boolean
  trustSource?: boolean
  provider?: string
  candidateProviders?: Readonly<Record<string, string>>
  log?: Sink
}

export interface CompareCheckOptions extends CallOptions {
  provider: string
  testCommand: string
  timeoutMs?: number
  log?: Sink
}

export interface CompareCheckResult {
  comparison: string
  candidate: string
  tree: string
  provider: string
  passed: boolean
}

export interface CompareMatrixOptions extends CallOptions {
  requireTree: string
  providers: readonly string[]
  testCommand: string
  parallel?: number
  timeoutMs?: number
}
export interface CompareMatrixTarget {
  provider: string
  ran: boolean
  passed: boolean
}
export type MatrixResult = Omit<CompareCheckResult, "provider"> & {
  targets: CompareMatrixTarget[]
}

export interface Candidate {
  id: string
  agent: string
  provider?: string
  state: string
  tests?: string
  error?: string
  lastOutput?: string
  branch?: string
  files?: number
  insertions?: number
  deletions?: number
  unsaved?: boolean
}

export interface FileChange {
  path: string
  status: string
  added: number
  removed: number
  binary?: boolean
  only?: boolean
}

export interface CandidateReview {
  id: string
  files: FileChange[]
  watch?: string[]
}

export interface Comparison {
  name: string
  candidates: Candidate[]
  review?: CandidateReview[]
}

export interface TerminalCommand {
  command: string
  args: string[]
  env?: Record<string, string>
}

interface ListEntry {
  id: string
  provider: { name: string }
  creationTimestamp: string
  lastUsed: string
}

const exitEvidenceMismatch = 2
const exitGoalNotDelivered = 3
const workspaceName = /^[a-z0-9][a-z0-9-]*$/
const envName = /^[A-Za-z_][A-Za-z0-9_]*$/
const typedSource = /^(git|image|local|container|snapshot):/

const putFile = `mkdir -p -- "$(dirname -- "$1")" && cat > "$1" && chmod "$2" "$1"`
const putDir = `mkdir -p -- "$1" && tar -xf - -C "$1"`
const getPath = `if [ -d "$1" ]; then printf d && tar -cf - -C "$1" .; else printf f && cat -- "$1"; fi`

export class Client {
  private readonly options: ClientOptions

  constructor(options: ClientOptions = {}) {
    this.options = { ...options }
  }

  async version(call: CallOptions = {}): Promise<string> {
    const out = await this.spawn({ args: ["--version"], signal: call.signal })
    return out.trim()
  }

  async create(options: CreateOptions): Promise<Workspace> {
    checkName(options.name)
    if (!options.source) {
      throw new Error(
        "a source is required: a repository URL, a folder or image:<ref>",
      )
    }
    await this.checkAbsent(options.name, options)
    const args = [
      ...createFlags(options),
      trustFlag(options.trustSource),
      ...sourceArgs(options.source),
    ]
    try {
      return await this.up(options.name, args, options, options.provider)
    } catch (error) {
      if (
        error instanceof DevsyError &&
        error.code === ErrorCode.WorkspaceUntrusted
      ) {
        await this.delete(options.name, { force: true }).catch(() => {})
      }
      throw error
    }
  }

  async fork(options: ForkOptions): Promise<ForkResult> {
    const { source, id, provider, commit, signal } = options
    checkForkName(source, 48, "source workspace ID")
    checkForkName(id, 48, "new workspace ID")
    checkForkName(provider, 32, "target provider")
    if (id === source) throw new Error("a different workspace ID is required")
    if (
      typeof commit !== "string" ||
      !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(commit)
    ) {
      throw new Error("a full lowercase Git commit ID is required")
    }
    if (
      typeof options.folder !== "string" ||
      !options.folder.trim() ||
      options.folder.includes("\0")
    ) {
      throw new Error("a new checkout folder is required")
    }
    const folder = resolve(options.folder)
    const out = await this.invoke({
      args: [
        "workspace",
        "fork",
        `--id=${id}`,
        `--to=${provider}`,
        `--workspace-folder=${folder}`,
        `--require-commit=${commit}`,
        "--",
        source,
      ],
      signal,
    })
    const got = JSON.parse(out) as Partial<ForkResult> | null
    if (
      got?.id !== id ||
      got.provider !== provider ||
      got.folder !== folder ||
      got.commit !== commit
    ) {
      throw new Error("devsy: workspace fork returned an unexpected result")
    }
    return { id, provider, folder, commit }
  }

  async start(name: string, options: UpOptions = {}): Promise<Workspace> {
    await this.status(name, options)
    return this.up(name, [trustFlag(options.trustSource), "--", name], options)
  }

  async status(name: string, call: CallOptions = {}): Promise<State> {
    checkName(name)
    const out = await this.invoke({
      args: ["workspace", "status", name],
      signal: call.signal,
    })
    return (JSON.parse(out) as { state: State }).state
  }

  async workspaceStartupPlan(
    folder: string,
    options: WorkspaceStartupPlanOptions = {},
  ): Promise<StartupPlan> {
    const out = await this.invoke({
      args: startupPlanArgs(folder, options.config),
      signal: options.signal,
    })
    return parseStartupPlan(out)
  }

  async setupStatus(
    name: string,
    runId: string,
    options: SetupStatusOptions = {},
  ): Promise<SetupVerdict> {
    checkName(name)
    const args = setupStatusArgs(name, runId, options.timeoutMs)
    let out = ""
    let failure: DevsyError | undefined
    try {
      await this.invoke({
        args,
        signal: options.signal,
        received: (text) => (out = text),
      })
    } catch (error) {
      if (!(error instanceof DevsyError) || error.exitCode !== 1) throw error
      failure = error
    }
    const verdict = parseSetupVerdict(out, runId)
    if (verdict && verdict.passed !== Boolean(failure)) return verdict
    if (failure) throw failure
    throw new Error("devsy: invalid setup verdict for the requested run")
  }

  async list(call: CallOptions = {}): Promise<Summary[]> {
    const out = await this.invoke({
      args: ["workspace", "list", "--skip-platform"],
      signal: call.signal,
    })
    return (JSON.parse(out) as ListEntry[]).map((entry) => ({
      name: entry.id,
      provider: entry.provider.name,
      created: new Date(entry.creationTimestamp),
      lastUsed: new Date(entry.lastUsed),
    }))
  }

  async stop(name: string, call: CallOptions = {}): Promise<void> {
    checkName(name)
    await this.invoke({
      args: ["workspace", "stop", name],
      signal: call.signal,
    })
  }

  async delete(name: string, options: DeleteOptions = {}): Promise<void> {
    checkName(name)
    const force = options.force ? ["--force"] : []
    await this.invoke({
      args: ["workspace", "delete", name, ...force],
      signal: options.signal,
    })
  }

  async verifyGoal(
    evidenceDir: string,
    call: CallOptions = {},
  ): Promise<GoalVerification> {
    if (!evidenceDir) throw new Error("an evidence folder is required")
    let out = ""
    let failure: unknown
    try {
      await this.invoke({
        args: ["agent", "verify", "--", evidenceDir],
        signal: call.signal,
        received: (text) => (out = text),
      })
    } catch (error) {
      failure = error
    }
    const mismatch =
      failure instanceof DevsyError && failure.exitCode === exitEvidenceMismatch
    if (failure && !mismatch) throw failure
    const verdict = parseVerification(out)
    if (verdict && verdict.matches !== mismatch) return verdict
    if (failure) throw failure
    throw new Error(
      `devsy: read the verification (needs devsy 1.39.0 or later): unexpected output ${JSON.stringify(out)}`,
    )
  }

  async verifyGoalRef(
    repository: string,
    goalId: string,
    options: GoalRefOptions = {},
  ): Promise<GoalRefVerification> {
    if (!repository || !goalId) {
      throw new Error("a local repository and a goal ID are required")
    }
    const args = ["agent", "verify", `--from-git=${goalId}`]
    if (options.requireCommit) {
      args.push(`--require-commit=${options.requireCommit}`)
    }
    if (options.requireDelivered) args.push("--require-delivered")
    let out = ""
    let code = 0
    let failure: DevsyError | undefined
    try {
      out = await this.invoke({
        args: [...args, "--", repository],
        signal: options.signal,
        received: (text) => (out = text),
      })
    } catch (error) {
      if (
        !(error instanceof DevsyError) ||
        (error.exitCode !== exitEvidenceMismatch &&
          error.exitCode !== exitGoalNotDelivered)
      ) {
        throw error
      }
      failure = error
      code = error.exitCode
    }
    const verdict = parseVerification(out)
    if (verdict?.id === goalId && validGoalRefVerdict(verdict, code, options)) {
      return { ...verdict, requirementsMet: code === 0 }
    }
    throw (
      failure ??
      new Error(
        "devsy: local Git evidence verification returned an invalid verdict",
      )
    )
  }

  async poolList(
    pool: string,
    call: CallOptions = {},
  ): Promise<PoolSessionList> {
    const out = await this.invoke({
      args: ["pool", "list", "--", pool],
      signal: call.signal,
    })
    const list: { sessions: PoolRecord[]; truncated: boolean } = JSON.parse(out)
    return {
      sessions: list.sessions.map(poolSession),
      truncated: list.truncated,
    }
  }

  async poolStatus(
    pool: string,
    session: string,
    call: CallOptions = {},
  ): Promise<PoolSession> {
    return this.readPoolSession(["status", "--", pool, session], call)
  }

  async poolStatusByRequest(
    pool: string,
    requestId: string,
    call: CallOptions = {},
  ): Promise<PoolSession> {
    if (!requestId) throw new Error("a request ID is required")
    return this.readPoolSession(
      ["status", `--request-id=${requestId}`, "--", pool],
      call,
    )
  }

  async poolWait(
    pool: string,
    session: string,
    options: PoolWaitOptions = {},
  ): Promise<PoolSession> {
    if (!pool || !session) {
      throw new Error("a pool name and session ID are required")
    }
    return this.readPoolSession(
      [...poolWaitArgs(options), "--", pool, session],
      options,
    )
  }

  async poolWaitByRequest(
    pool: string,
    requestId: string,
    options: PoolWaitOptions = {},
  ): Promise<PoolSession> {
    if (!pool || !requestId) {
      throw new Error("a pool name and request ID are required")
    }
    return this.readPoolSession(
      [...poolWaitArgs(options), `--request-id=${requestId}`, "--", pool],
      options,
    )
  }

  private async readPoolSession(
    args: string[],
    call: CallOptions,
  ): Promise<PoolSession> {
    const out = await this.invoke({
      args: ["pool", ...args],
      signal: call.signal,
    })
    return poolSession(JSON.parse(out))
  }

  async agentStart(options: AgentStartOptions): Promise<AgentTask> {
    checkTask(options.workspace, options.name)
    if (!options.task || !options.agent) {
      throw new Error("a task and an agent are required")
    }
    return this.agentTask({
      args: [
        "agent",
        "start",
        ...agentStartFlags(options),
        "--",
        options.workspace,
      ],
      signal: options.signal,
      stderr: options.log,
    })
  }

  async agentStatus(
    workspace?: string,
    name?: string,
    call: CallOptions = {},
  ): Promise<AgentTask[]> {
    let target: string[] = []
    if (workspace || name) {
      checkTask(workspace ?? "", name)
      target = taskTarget(workspace ?? "", name)
    }
    const out = await this.invoke({
      args: ["agent", "status", ...target],
      signal: call.signal,
    })
    return JSON.parse(out) as AgentTask[]
  }

  async agentInbox(options: AgentInboxOptions = {}): Promise<AgentInboxResult> {
    const out = await this.invoke({
      args: inboxArgs(options),
      signal: options.signal,
    })
    return parseAgentInbox(out)
  }

  async agentWait(
    workspace: string,
    name: string,
    call: CallOptions = {},
  ): Promise<AgentTask> {
    if (typeof workspace !== "string" || typeof name !== "string") {
      throw new Error("a workspace and a task name are required")
    }
    checkName(workspace)
    checkName(name)
    let out = ""
    let failure: unknown
    try {
      await this.invoke({
        args: ["agent", "wait", "--", workspace, name],
        signal: call.signal,
        received: (text) => (out = text),
      })
    } catch (error) {
      failure = error
    }
    const notDone = failure instanceof DevsyError && failure.exitCode === 1
    if (failure !== undefined && !notDone) throw failure
    const task = readWaitTask(out, workspace, name, notDone)
    if (task) return task
    if (failure !== undefined) throw failure
    throw new Error(
      "devsy: agent wait returned no matching final task; use a CLI that supports JSON agent wait",
    )
  }

  async agentAnswer(
    workspace: string,
    answer: string,
    options: AgentAnswerOptions = {},
  ): Promise<AgentTask> {
    checkTask(workspace, options.name)
    if (!answer) throw new Error("an answer is required")
    const passed = (options.passEnv ?? []).map((v) => `--pass-env=${v}`)
    return this.agentTask({
      args: [
        "agent",
        "answer",
        ...passed,
        ...flag("--question-id", options.questionId),
        ...flag("--name", options.name),
        "--",
        workspace,
        answer,
      ],
      signal: options.signal,
    })
  }

  async agentDiff(
    workspace: string,
    name?: string,
    call: CallOptions = {},
  ): Promise<string> {
    checkTask(workspace, name)
    return this.invoke({
      args: ["agent", "diff", ...taskTarget(workspace, name)],
      signal: call.signal,
    })
  }

  async agentReview(
    workspace: string,
    name: string,
    call: CallOptions = {},
  ): Promise<AgentReview> {
    checkNamedTask(workspace, name)
    const out = await this.invoke({
      args: ["agent", "review", "--", workspace, name],
      signal: call.signal,
    })
    const review = JSON.parse(out) as AgentReview | null
    if (
      review?.state?.name !== name ||
      typeof review.state.status !== "string" ||
      !review.state.status ||
      typeof review.diff !== "string" ||
      (review.id !== undefined && (typeof review.id !== "string" || !review.id))
    ) {
      throw new Error("devsy: invalid review for the requested agent task")
    }
    return review
  }

  async agentKeep(
    workspace: string,
    options: AgentKeepOptions = {},
  ): Promise<AgentTask> {
    checkTask(workspace, options.name)
    return this.keepAgent(workspace, options, ["agent", "keep"])
  }

  async agentKeepReviewed(
    workspace: string,
    options: AgentKeepReviewedOptions,
  ): Promise<AgentTask> {
    checkNamedTask(workspace, options.name)
    const { reviewId } = options
    if (typeof reviewId !== "string" || !reviewId) {
      throw new Error("a review ID is required")
    }
    return this.keepAgent(workspace, options, [
      "agent",
      "keep",
      `--review-id=${reviewId}`,
    ])
  }

  async agentDiscardReviewed(
    workspace: string,
    options: AgentDiscardReviewedOptions,
  ): Promise<AgentDiscardReceipt> {
    checkNamedTask(workspace, options.name)
    if (typeof options.reviewId !== "string" || !options.reviewId.trim()) {
      throw new Error("a review ID is required")
    }
    const out = await this.invoke({
      args: [
        "agent",
        "discard",
        `--review-id=${options.reviewId}`,
        "--",
        workspace,
        options.name,
      ],
      signal: options.signal,
    })
    const reply: unknown = JSON.parse(out)
    if (!Array.isArray(reply) || reply.length !== 1) {
      throw new Error(
        "devsy: invalid discard receipt for the requested agent task",
      )
    }
    const receipt = reply[0] as AgentDiscardReceipt | null
    if (
      receipt?.workspace !== workspace ||
      receipt.name !== options.name ||
      receipt.discarded !== true
    ) {
      throw new Error(
        "devsy: invalid discard receipt for the requested agent task",
      )
    }
    return { workspace, name: options.name, discarded: true }
  }

  private keepAgent(
    workspace: string,
    options: AgentKeepOptions,
    command: string[],
  ): Promise<AgentTask> {
    return this.agentTask({
      args: [
        ...command,
        ...flag("--branch", options.branch),
        ...flag("--source", options.source),
        ...taskTarget(workspace, options.name),
      ],
      signal: options.signal,
    })
  }

  private async agentTask(
    invocation: Omit<Invocation, "binary" | "env">,
  ): Promise<AgentTask> {
    const out = await this.invoke(invocation)
    const task = JSON.parse(out) as AgentTask
    if (!task.name) throw new Error("devsy: agent returned no task")
    return task
  }

  async compare(options: CompareOptions): Promise<Comparison> {
    checkName(options.name)
    if (!options.source || !options.task || options.agents.length === 0) {
      throw new Error(
        "a source folder, a task and at least one agent are required",
      )
    }
    return this.comparison(
      {
        args: [
          "agent",
          "compare",
          "run",
          options.name,
          ...compareFlags(options),
        ],
        signal: options.signal,
        stderr: options.log,
      },
      options.provider,
    )
  }

  async compareStatus(
    name: string,
    call: CallOptions = {},
  ): Promise<Comparison> {
    checkName(name)
    return this.comparison({
      args: ["agent", "compare", "status", name],
      signal: call.signal,
    })
  }

  async compareAnswer(
    name: string,
    candidate: string,
    answer: string,
    call: CallOptions = {},
  ): Promise<Comparison> {
    checkName(name)
    checkName(candidate)
    return this.comparison({
      args: ["agent", "compare", "answer", "--", name, candidate, answer],
      signal: call.signal,
    })
  }

  async compareDiff(
    name: string,
    candidate: string,
    other?: string,
    call: CallOptions = {},
  ): Promise<string> {
    const names = other ? [name, candidate, other] : [name, candidate]
    names.forEach(checkName)
    return this.invoke({
      args: ["agent", "compare", "diff", ...names],
      signal: call.signal,
    })
  }

  async compareCheck(
    name: string,
    candidate: string,
    options: CompareCheckOptions,
  ): Promise<CompareCheckResult> {
    checkName(name)
    checkName(candidate)
    const args = [
      "agent",
      "compare",
      "check",
      name,
      candidate,
      ...compareCheckFlags(options),
    ]
    let out = ""
    try {
      await this.invoke(
        {
          args,
          signal: options.signal,
          stderr: options.log,
          received: (text) => (out = text),
        },
        options.provider,
      )
    } catch (error) {
      if (error instanceof DevsyError || error instanceof ExitError) {
        const result = parseCompareCheck(out, name, candidate, options.provider)
        if (result && !result.passed) error.checkResult = result
      }
      throw error
    }
    const result = parseCompareCheck(out, name, candidate, options.provider)
    if (!result?.passed) {
      throw new Error(
        "devsy: invalid result for the requested comparison check",
      )
    }
    return result
  }

  async compareKeep(
    name: string,
    candidate: string,
    branch?: string,
    call: CallOptions = {},
  ): Promise<void> {
    checkName(name)
    checkName(candidate)
    const flags = branch ? [`--branch=${branch}`] : []
    await this.invoke({
      args: ["agent", "compare", "keep", name, candidate, ...flags],
      signal: call.signal,
    })
  }

  async compareMatrix(
    name: string,
    candidate: string,
    options: CompareMatrixOptions,
  ): Promise<MatrixResult> {
    checkName(name)
    checkName(candidate)
    const flags = matrixFlags(options)
    const args = ["agent", "compare", "matrix", name, candidate, ...flags]
    const request = { ...options, providers: [...options.providers] }
    let out = ""
    const { signal } = options
    try {
      await this.invoke({ args, signal, received: (text) => (out = text) })
    } catch (error) {
      if (error instanceof DevsyError || error instanceof ExitError) {
        const result = parseMatrix(out, name, candidate, request)
        if (result && !result.passed) error.matrixResult = result
      }
      throw error
    }
    const result = parseMatrix(out, name, candidate, request)
    if (!result?.passed) throw new Error("invalid comparison matrix result")
    return result
  }

  async compareDelete(
    name: string,
    options: DeleteOptions = {},
  ): Promise<void> {
    checkName(name)
    const force = options.force ? ["--force"] : []
    await this.invoke({
      args: ["agent", "compare", "delete", name, ...force],
      signal: options.signal,
    })
  }

  private async comparison(
    invocation: Omit<Invocation, "binary" | "env">,
    provider?: string,
  ): Promise<Comparison> {
    let out = ""
    let failure: unknown
    try {
      await this.invoke(
        { ...invocation, received: (text) => (out = text) },
        provider,
      )
    } catch (error) {
      failure = error
    }
    const comparison = parseComparison(out)
    if (failure) {
      if (comparison && failure instanceof DevsyError) {
        failure.comparison = comparison
      }
      throw failure
    }
    if (!comparison) throw new Error("devsy: compare returned no result")
    return comparison
  }

  async exec(
    name: string,
    command: string[],
    options: ExecOptions = {},
  ): Promise<void> {
    const { stdout } = options
    await this.ssh(name, command, options, async (out) => {
      for await (const chunk of out) stdout?.(chunk as Buffer)
    })
  }

  async output(
    name: string,
    command: string[],
    options: Omit<ExecOptions, "stdout" | "stderr"> = {},
  ): Promise<Buffer> {
    const stdout: Buffer[] = []
    const stderr: Buffer[] = []
    try {
      await this.exec(name, command, {
        ...options,
        stdout: (chunk) => stdout.push(chunk),
        stderr: (chunk) => stderr.push(chunk),
      })
    } catch (error) {
      if (!(error instanceof ExitError)) throw error
      throw new ExitError(error.code, Buffer.concat(stderr).toString().trim())
    }
    return Buffer.concat(stdout)
  }

  terminal(name: string): TerminalCommand {
    checkName(name)
    const global = [this.credentialsFlag()]
    if (this.options.context) {
      global.unshift(`--context=${this.options.context}`)
    }
    if (this.options.home) global.unshift(`--home=${this.options.home}`)
    return {
      command: this.binary(),
      args: [...global, ...this.sshArgs(name)],
      env: this.options.env,
    }
  }

  async copyTo(
    name: string,
    hostPath: string,
    workspacePath: string,
    call: CallOptions = {},
  ): Promise<void> {
    const info = await stat(hostPath)
    const command = info.isDirectory()
      ? ["sh", "-c", putDir, "sh", workspacePath]
      : [
          "sh",
          "-c",
          putFile,
          "sh",
          workspacePath,
          (info.mode & 0o777).toString(8),
        ]
    const stdin: Readable = info.isDirectory()
      ? Readable.from(pack(hostPath), { objectMode: false })
      : createReadStream(hostPath)
    let packFailure: unknown
    stdin.on("error", (error) => {
      packFailure = error
    })
    try {
      await this.exec(name, command, { stdin, signal: call.signal })
    } catch (error) {
      throw packFailure ?? error
    } finally {
      stdin.destroy()
    }
    if (packFailure) throw packFailure
  }

  async copyFrom(
    name: string,
    workspacePath: string,
    hostPath: string,
    call: CallOptions = {},
  ): Promise<void> {
    const command = ["sh", "-c", getPath, "sh", workspacePath]
    let received: Received | undefined
    try {
      await this.ssh(name, command, { signal: call.signal }, async (stdout) => {
        received = await receive(stdout, hostPath)
      })
      await received?.commit()
    } finally {
      await received?.discard()
    }
  }

  private async ssh(
    name: string,
    command: string[],
    options: ExecOptions,
    consume: Invocation["consume"],
  ): Promise<void> {
    checkName(name)
    const script = shellScript(command, options)
    await this.invoke({
      args: this.sshArgs(name, `--command=${script}`),
      signal: options.signal,
      stdin: options.stdin,
      stderr: options.stderr ?? (() => {}),
      consume,
    })
  }

  private sshArgs(name: string, ...extra: string[]): string[] {
    const isolation = this.options.shareHostCredentials
      ? []
      : ["--agent-forwarding=false", "--start-services=false"]
    return ["workspace", "ssh", name, "--no-start", ...isolation, ...extra]
  }

  private async checkAbsent(name: string, call: CallOptions): Promise<void> {
    try {
      await this.status(name, call)
    } catch (error) {
      if (
        error instanceof DevsyError &&
        error.code === ErrorCode.WorkspaceNotFound
      ) {
        return
      }
      throw error
    }
    throw new DevsyError(
      ErrorCode.WorkspaceExists,
      `workspace "${name}" already exists`,
      "use start, or delete it first",
    )
  }

  private async up(
    name: string,
    args: string[],
    options: UpOptions,
    provider?: string,
  ): Promise<Workspace> {
    const out = await this.invoke(
      {
        args: [
          "workspace",
          "up",
          "--ide=none",
          "--ssh-configure=false",
          ...args,
        ],
        signal: options.signal,
        stderr: options.log,
      },
      provider,
    )
    const result = lastEnvelope(out, "result")
    if (!result) throw new Error("devsy: workspace up returned no result")
    return {
      name,
      containerId: result.containerId ?? "",
      user: result.remoteUser ?? "",
      folder: result.remoteWorkspaceFolder ?? "",
      ...(result.runId && { runId: result.runId }),
    }
  }

  private invoke(
    invocation: Omit<Invocation, "binary" | "env">,
    provider?: string,
  ): Promise<string> {
    const global = ["--result-format=json", "--no-status", "--log-format=json"]
    if (!invocation.stderr) global.push("--log-level=error")
    if (this.options.context) {
      global.push(`--context=${this.options.context}`)
    }
    if (this.options.home) global.push(`--home=${this.options.home}`)
    if (provider) global.push(`--provider=${provider}`)
    global.push(this.credentialsFlag())
    return this.spawn({
      ...invocation,
      args: [...global, ...invocation.args],
    })
  }

  private spawn(
    invocation: Omit<Invocation, "binary" | "env">,
  ): Promise<string> {
    return run({
      ...invocation,
      binary: this.binary(),
      env: this.options.env,
    })
  }

  private binary(): string {
    return this.options.binary ?? "devsy"
  }

  private credentialsFlag(): string {
    return `--no-host-credentials=${!this.options.shareHostCredentials}`
  }
}

function poolWaitArgs({ timeoutMs = 0 }: PoolWaitOptions): string[] {
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 0) {
    throw new Error("wait timeout must be a nonnegative number of milliseconds")
  }
  return timeoutMs > 0 ? ["wait", `--timeout=${timeoutMs}ms`] : ["wait"]
}

function poolSession(record: PoolRecord): PoolSession {
  if (!record.id) throw new Error("devsy: pool returned no session")
  return {
    id: record.id,
    pool: record.pool,
    state: record.state,
    created: new Date(record.created),
    updated: new Date(record.updated),
    reason: record.reason,
    endReason: record.end_reason,
    endedAt: record.ended_at ? new Date(record.ended_at) : undefined,
    exitCode: record.exit_code,
  }
}

function checkForkName(value: string, maxLength: number, label: string): void {
  if (
    typeof value !== "string" ||
    value.length > maxLength ||
    !/^[a-z0-9-]+$/.test(value)
  ) {
    throw new Error(`a valid ${label} is required`)
  }
}

function checkName(name: string): void {
  if (!workspaceName.test(name)) {
    throw new Error(
      `invalid workspace name "${name}": use lowercase letters, digits and dashes`,
    )
  }
}

function checkTask(workspace: string, name: string | undefined): void {
  checkName(workspace)
  if (name) checkName(name)
}

function checkNamedTask(workspace: string, name: string): void {
  if (typeof workspace !== "string" || typeof name !== "string") {
    throw new Error("a workspace and a task name are required")
  }
  checkName(workspace)
  checkName(name)
}

function taskTarget(workspace: string, name: string | undefined): string[] {
  return name ? ["--", workspace, name] : ["--", workspace]
}

function agentStartFlags(options: AgentStartOptions): string[] {
  const optional = [
    ["--name", options.name],
    ["--waiting-exit", options.waitingExit],
    ["--login-exit", options.loginExit],
    ["--timeout", options.timeoutSeconds && `${options.timeoutSeconds}s`],
  ]
    .filter(([, value]) => value)
    .map(([name, value]) => `${name}=${value}`)
  return [
    `--task=${options.task}`,
    `--agent=${options.agent}`,
    ...(options.passEnv ?? []).map((value) => `--pass-env=${value}`),
    ...optional,
    ...(options.replace ? ["--replace"] : []),
    ...agentSetupFlags(options.setup),
  ]
}

function agentSetupFlags(setup: AgentSetupOptions | undefined): string[] {
  if (setup === undefined) return []
  const { runId, timeoutMs = 0 } = setup
  if (
    typeof runId !== "string" ||
    !runId.trim() ||
    runId.trim() === "latest" ||
    !Number.isSafeInteger(timeoutMs) ||
    timeoutMs < 0 ||
    timeoutMs > 9223372036854
  ) {
    throw new Error(
      "an exact setup run ID and nonnegative bounded timeout are required",
    )
  }
  return [
    `--require-setup=${runId}`,
    ...(timeoutMs ? [`--setup-timeout=${timeoutMs}ms`] : []),
  ]
}

function compareFlags(options: CompareOptions): string[] {
  const repeated = [
    ...options.agents.map((value) => `--agent=${value}`),
    ...(options.passEnv ?? []).map((value) => `--pass-env=${value}`),
    ...(options.secrets ?? []).map((value) => `--secret=${value}`),
  ]
  const optional = [
    ["--tries", options.tries],
    ["--waiting-exit", options.waitingExit],
    ["--login-exit", options.loginExit],
    ["--test-cmd", options.testCommand],
    ["--setup-cmd", options.setupCommand],
    ["--parallel", options.parallel],
    ["--timeout", options.timeoutSeconds && `${options.timeoutSeconds}s`],
  ]
    .filter(([, value]) => value)
    .map(([flag, value]) => `${flag}=${value}`)
  return [
    `--source=${options.source}`,
    `--task=${options.task}`,
    ...repeated,
    ...optional,
    ...(options.includeUncommitted ? ["--include-uncommitted"] : []),
    ...(options.trustSource ? ["--trust-repository"] : []),
    ...candidateProviderFlags(options.candidateProviders),
  ]
}

function candidateProviderFlags(
  providers: Readonly<Record<string, string>> = {},
): string[] {
  return Object.keys(providers)
    .sort()
    .map((candidate) => {
      const provider = providers[candidate]
      if (!candidate.trim() || !provider.trim()) {
        throw new Error(
          "candidate provider mappings require a nonempty selector and provider",
        )
      }
      return `--candidate-provider=${candidate}=${provider}`
    })
}

function compareCheckFlags(options: CompareCheckOptions): string[] {
  if (
    typeof options.provider !== "string" ||
    !/^[a-z0-9-]{1,32}$/.test(options.provider)
  ) {
    throw new Error("a valid provider is required for the comparison check")
  }
  if (!options.testCommand?.trim()) {
    throw new Error("a test command is required for the comparison check")
  }
  const timeoutMs = options.timeoutMs ?? 0
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 0) {
    throw new Error(
      "check timeout must be a nonnegative number of milliseconds",
    )
  }
  return [
    `--test-cmd=${options.testCommand}`,
    ...flag("--timeout", timeoutMs ? `${timeoutMs}ms` : undefined),
  ]
}

const nonDoneWaitStates = [
  "waiting",
  "failed",
  "no_login",
  "stopped",
  "interrupted",
]

function readWaitTask(
  out: string,
  workspace: string,
  name: string,
  notDone: boolean,
): AgentTask | undefined {
  let task: AgentTask | null
  try {
    task = JSON.parse(out)
  } catch {
    return undefined
  }
  if (task?.workspace !== workspace || task.name !== name || task.unreachable) {
    return undefined
  }
  const matches = notDone
    ? nonDoneWaitStates.includes(task.status)
    : task.status === "done"
  return matches && validWaitFields(task) ? task : undefined
}

function validWaitFields(task: AgentTask): boolean {
  const strings = [
    task.agent,
    task.task,
    task.question,
    task.questionId,
    task.lastOutput,
    task.error,
    task.keptBranch,
    task.keptCommit,
    task.deliveredTo,
    task.unreachable,
  ]
  return (
    strings.every(
      (value) => value === undefined || typeof value === "string",
    ) &&
    [task.files, task.added, task.removed].every(
      (value) => value === undefined || Number.isSafeInteger(value),
    ) &&
    (task.kept === undefined || typeof task.kept === "boolean") &&
    (task.options === undefined ||
      (Array.isArray(task.options) &&
        task.options.every((option) => typeof option === "string")))
  )
}

function parseVerification(out: string): GoalVerification | undefined {
  try {
    const { id, outcome, matches, problems } = JSON.parse(out)
    const valid =
      typeof id === "string" &&
      id !== "" &&
      typeof outcome === "string" &&
      typeof matches === "boolean" &&
      Array.isArray(problems) &&
      problems.every((problem) => typeof problem === "string")
    return valid ? { id, outcome, matches, problems } : undefined
  } catch {
    return undefined
  }
}

function validGoalRefVerdict(
  verdict: GoalVerification,
  code: number,
  options: GoalRefOptions,
): boolean {
  if (!verdict.outcome || verdict.matches !== (verdict.problems.length === 0)) {
    return false
  }
  if (!verdict.matches) return code === exitEvidenceMismatch
  if (
    verdict.outcome !== "delivered" &&
    (options.requireDelivered || options.requireCommit)
  ) {
    return code === exitGoalNotDelivered
  }
  return (
    code === 0 ||
    (code === exitGoalNotDelivered && Boolean(options.requireCommit))
  )
}

function parseComparison(out: string): Comparison | undefined {
  try {
    const parsed = JSON.parse(out) as Comparison
    return parsed.name ? parsed : undefined
  } catch {
    return undefined
  }
}

function parseCompareCheck(
  out: string,
  name: string,
  candidate: string,
  provider: string,
): CompareCheckResult | undefined {
  try {
    const reply: CompareCheckResult | null = JSON.parse(out)
    if (
      reply?.comparison !== name ||
      reply.candidate !== candidate ||
      reply.provider !== provider
    ) {
      return undefined
    }
    const { tree, passed } = reply
    if (
      typeof tree === "string" &&
      /^[0-9a-f]{40}(?:[0-9a-f]{24})?$/.test(tree) &&
      typeof passed === "boolean"
    ) {
      return { comparison: name, candidate, tree, provider, passed }
    }
  } catch {
    return undefined
  }
  return undefined
}

function matrixFlags(opts: CompareMatrixOptions): string[] {
  const { requireTree: tree, providers, testCommand: cmd } = opts
  const parallel = opts.parallel ?? 0
  const ms = opts.timeoutMs ?? 0
  if (!/^[0-9a-f]{40}([0-9a-f]{24})?$/.test(tree) || !cmd?.trim())
    throw new Error("a full reviewed tree and test command are required")
  if (!Array.isArray(providers) || !providers.length || providers.length > 16)
    throw new Error("specify between 1 and 16 target providers")
  if (!Number.isInteger(parallel) || parallel < 0 || parallel > 16)
    throw new Error("parallelism must be between 1 and 16, or zero")
  if (!Number.isSafeInteger(ms) || ms < 0 || ms > 9_223_372_036_854)
    throw new Error("invalid per-target timeout in milliseconds")
  return [
    `--require-tree=${tree}`,
    `--test-cmd=${cmd}`,
    ...providers.map((p) => `--target-provider=${p}`),
    ...flag("--parallel", parallel ? String(parallel) : undefined),
    ...flag("--timeout", ms ? `${ms}ms` : undefined),
  ]
}

function parseMatrix(
  out: string,
  name: string,
  id: string,
  opts: CompareMatrixOptions,
): MatrixResult | undefined {
  try {
    const reply: MatrixResult = JSON.parse(out)
    if (reply.comparison !== name || reply.candidate !== id) return undefined
    if (reply.tree !== opts.requireTree) return undefined
    const { passed, targets } = reply
    if (typeof passed !== "boolean" || !Array.isArray(targets)) return undefined
    if (targets.length !== opts.providers.length) return undefined
    const invalid = targets.some((t, i) => {
      if (t?.provider !== opts.providers[i]) return true
      if (typeof t.ran !== "boolean" || typeof t.passed !== "boolean")
        return true
      return (t.passed && !t.ran) || (passed && !t.passed)
    })
    if (invalid) return undefined
    return reply
  } catch {
    return undefined
  }
}

function trustFlag(trusted: boolean | undefined): string {
  return trusted ? "--trust" : "--require-trust"
}

function sourceArgs(source: string): string[] {
  return typedSource.test(source) ? [`--source=${source}`] : ["--", source]
}

function createFlags(options: CreateOptions): string[] {
  const env = Object.entries(options.env ?? {})
    .sort(([a], [b]) => (a < b ? -1 : 1))
    .map(([key, value]) => `--workspace-env=${key}=${value}`)
  return [
    `--id=${options.name}`,
    ...flag("--devcontainer", options.devcontainer),
    ...flag("--machine-profile", options.machineProfile),
    ...env,
    ...flag("--expires-after", duration(options.expiresAfterSeconds)),
    ...(options.deleteOnExpiry ? ["--on-expiry=delete"] : []),
  ]
}

function flag(name: string, value: string | undefined): string[] {
  return value ? [`${name}=${value}`] : []
}

function duration(seconds: number | undefined): string | undefined {
  if (seconds === undefined || seconds <= 0) return undefined
  if (!Number.isInteger(seconds)) {
    throw new Error("expiresAfterSeconds must be a whole number")
  }
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = `${seconds % 60}s`
  if (hours > 0) return `${hours}h${minutes}m${rest}`
  return minutes > 0 ? `${minutes}m${rest}` : rest
}

function quote(arg: string): string {
  return `'${arg.replaceAll("'", `'\\''`)}'`
}

function shellScript(command: string[], options: ExecOptions): string {
  if (command.length === 0) throw new Error("a command is required")
  const env = Object.entries(options.env ?? {}).sort(([a], [b]) =>
    a < b ? -1 : 1,
  )
  for (const [key] of env) {
    if (!envName.test(key)) {
      throw new Error(`invalid environment variable name "${key}"`)
    }
  }
  return [
    ...(options.cwd ? [`cd -- ${quote(options.cwd)} &&`] : []),
    "exec",
    ...(env.length > 0 ? ["env"] : []),
    ...env.map(([key, value]) => quote(`${key}=${value}`)),
    ...command.map(quote),
  ].join(" ")
}
