import assert from "node:assert/strict"
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join, resolve } from "node:path"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import {
  type AgentInboxGroup,
  type AgentTask,
  Client,
  type ClientOptions,
  type Comparison,
  DevsyError,
  ExitError,
  type PoolSession,
} from "../src/index.ts"

interface Input {
  name: string
  workspace?: string
  group?: AgentInboxGroup
  session?: string
  source?: string
  provider?: string
  devcontainer?: string
  config?: string
  machineProfile?: string
  env?: Record<string, string>
  expiresAfterSeconds?: number
  deleteOnExpiry?: boolean
  force?: boolean
  trustSource?: boolean
  args?: string[]
  cwd?: string
  task?: string
  taskName?: string
  agents?: string[]
  candidateProviders?: Readonly<Record<string, string>>
  tries?: number
  testCommand?: string
  candidate?: string
  other?: string
  branch?: string
  reviewId?: string
  agent?: string
  answer?: string
  directory?: string
  requestId?: string
  runId?: string
  setup?: { runId: string; timeoutMs?: number }
  timeoutMs?: number
  requireTree?: string
  providers?: string[]
  parallel?: number
  id?: string
  folder?: string
  commit?: string
}

interface Expected {
  code?: string
  message?: string
  exitCode?: number
  commandExit?: number
  invalid?: boolean
}

interface Case {
  name: string
  operation: keyof typeof operations
  input: Input
  client?: ClientOptions
  replies: unknown[]
  calls: string[][]
  result?: unknown
  error?: Expected
  stderr?: string
}

type Operation = (
  client: Client,
  input: Input,
  stderr: Buffer[],
) => Promise<unknown>

function fields(task: AgentTask) {
  return {
    workspace: task.workspace,
    name: task.name ?? "",
    status: task.status ?? "",
    branch: task.keptBranch ?? "",
    deliveredTo: task.deliveredTo ?? "",
    ...(task.unreachable && { unreachable: task.unreachable }),
    ...(task.turn !== undefined && { turn: task.turn }),
    ...(task.exitCode !== undefined && { exitCode: task.exitCode }),
  }
}

function poolFields(session: PoolSession) {
  return {
    id: session.id,
    pool: session.pool,
    state: session.state,
    created: session.created.toISOString().replace(".000Z", "Z"),
    updated: session.updated.toISOString().replace(".000Z", "Z"),
    ...(session.reason && { reason: session.reason }),
    ...(session.endReason && { end_reason: session.endReason }),
    ...(session.endedAt && {
      ended_at: session.endedAt.toISOString().replace(".000Z", "Z"),
    }),
    ...(session.exitCode !== undefined && { exit_code: session.exitCode }),
  }
}

function comparisonCandidates(comparison: Comparison) {
  return comparison.candidates.map(({ id, state, provider }) => ({
    id,
    state,
    ...(provider !== undefined && { provider }),
  }))
}

const operations = {
  workspaceStartupPlan: (client, { folder = "", config }) =>
    client.workspaceStartupPlan(folder, { config }),
  agentInbox: (client, { workspace, group }) =>
    client.agentInbox({ workspace, group }),
  compareMatrix: (
    client,
    {
      name,
      candidate = "",
      requireTree = "",
      providers = [],
      testCommand = "",
      parallel,
      timeoutMs,
    },
  ) =>
    client.compareMatrix(name, candidate, {
      requireTree,
      providers,
      testCommand,
      parallel,
      timeoutMs,
    }),
  status: (client, { name }) => client.status(name),
  setupStatus: (client, { name, runId = "", timeoutMs }) =>
    client.setupStatus(name, runId, { timeoutMs }),
  list: async (client) =>
    (await client.list()).map(({ name, provider }) => ({ name, provider })),
  stop: (client, { name }) => client.stop(name),
  delete: (client, { name, force }) => client.delete(name, { force }),
  create: (client, input) =>
    client.create({ ...input, source: input.source ?? "" }),
  fork: (
    client,
    { source = "", id = "", provider = "", folder = "", commit = "" },
  ) => client.fork({ source, id, provider, folder, commit }),
  start: (client, { name, trustSource }) => client.start(name, { trustSource }),
  exec: (client, { name, args = [], cwd, env }, stderr) =>
    client.exec(name, args, {
      cwd,
      env,
      stderr: (chunk) => stderr.push(chunk),
    }),
  poolList: async (client, { name }) => {
    const { sessions, truncated } = await client.poolList(name)
    return { sessions: sessions.map(poolFields), truncated }
  },
  poolStatus: async (client, { name, session = "" }) =>
    poolFields(await client.poolStatus(name, session)),
  poolStatusByRequest: async (client, { name, requestId = "" }) =>
    poolFields(await client.poolStatusByRequest(name, requestId)),
  poolWait: async (client, { name, session = "", timeoutMs }) =>
    poolFields(await client.poolWait(name, session, { timeoutMs })),
  poolWaitByRequest: async (client, { name, requestId = "", timeoutMs }) =>
    poolFields(await client.poolWaitByRequest(name, requestId, { timeoutMs })),
  agentStart: async (client, { name, task = "", agent = "", setup }) =>
    fields(await client.agentStart({ workspace: name, task, agent, setup })),
  agentStatus: async (client, { name }) =>
    (await client.agentStatus(name)).map(fields),
  agentAnswer: async (client, { name, answer = "" }) =>
    fields(await client.agentAnswer(name, answer)),
  agentDiff: (client, { name }) => client.agentDiff(name),
  verifyGoal: (client, { directory = "" }) => client.verifyGoal(directory),
  agentReview: (client, { name, taskName = "" }) =>
    client.agentReview(name, taskName),
  agentKeep: async (client, { name, branch, source }) =>
    fields(await client.agentKeep(name, { branch, source })),
  agentKeepReviewed: async (
    client,
    { name, taskName = "", reviewId = "", branch, source },
  ) =>
    fields(
      await client.agentKeepReviewed(name, {
        name: taskName,
        reviewId,
        branch,
        source,
      }),
    ),
  agentDiscardReviewed: (client, { name, taskName = "", reviewId = "" }) =>
    client.agentDiscardReviewed(name, { name: taskName, reviewId }),
  agentWait: async (client, { name, taskName = "" }) => {
    const task = await client.agentWait(name, taskName)
    return {
      workspace: task.workspace,
      name: task.name,
      status: task.status,
      question: task.question ?? "",
      questionId: task.questionId ?? "",
      options: task.options ?? [],
      error: task.error ?? "",
    }
  },
  compare: async (client, { source = "", task = "", agents = [], ...input }) =>
    comparisonCandidates(
      await client.compare({ ...input, source, task, agents }),
    ),
  compareStatus: async (client, { name }) =>
    comparisonCandidates(await client.compareStatus(name)),
  compareDiff: (client, { name, candidate = "", other }) =>
    client.compareDiff(name, candidate, other),
  compareCheck: (
    client,
    { name, candidate = "", provider = "", testCommand = "", timeoutMs },
  ) =>
    client.compareCheck(name, candidate, { provider, testCommand, timeoutMs }),
  compareKeep: (client, { name, candidate = "", branch }) =>
    client.compareKeep(name, candidate, branch),
  compareDelete: (client, { name, force }) =>
    client.compareDelete(name, { force }),
} satisfies Record<string, Operation>

const binary = fileURLToPath(new URL("fake-devsy.ts", import.meta.url))
async function readCases(name: string): Promise<Case[]> {
  const text = await readFile(
    new URL(`../../conformance/${name}`, import.meta.url),
    "utf8",
  )
  const path = JSON.stringify(resolve("fork checkout"))
  return JSON.parse(
    text
      .replaceAll(String.raw`\"@checkout@\"`, () =>
        JSON.stringify(path).slice(1, -1),
      )
      .replaceAll("@checkout@", () => path.slice(1, -1)),
  )
}

const cases = [
  ...(await readCases("cases.json")),
  ...(await readCases("setup-status.json")),
  ...(await readCases("agent-setup.json")),
  ...(await readCases("inbox-cases.json")),
  ...(await readCases("startup-plan-cases.json")),
  ...(await readCases("discard-cases.json")),
  ...(await readCases("matrix.json")),
  ...(await readCases("fork-cases.json")),
]

test("setup status preserves cancellation", async () => {
  const reason = new Error("caller cancelled")
  const client = new Client({ binary })
  await assert.rejects(
    client.setupStatus("ws", "run-one", {
      timeoutMs: 1500,
      signal: AbortSignal.abort(reason),
    }),
    (error) => error === reason,
  )
})

test("agent wait preserves cancellation", async () => {
  const controller = new AbortController()
  const reason = new Error("stop waiting")
  controller.abort(reason)
  const client = new Client({ binary })
  await assert.rejects(
    client.agentWait("ws", "fix", { signal: controller.signal }),
    (error) => error === reason,
  )
})

test("compare matrix preserves caller cancellation", async () => {
  const reason = new Error("caller cancelled")
  const client = new Client({ binary })
  await assert.rejects(
    client.compareMatrix("demo", "a", {
      requireTree: "a".repeat(40),
      providers: ["incus"],
      testCommand: "make test",
      signal: AbortSignal.abort(reason),
    }),
    (error) => error === reason,
  )
})

function matches(error: unknown, want: Expected): boolean {
  if (want.invalid) {
    return !(error instanceof DevsyError || error instanceof ExitError)
  }
  if (want.commandExit) {
    return error instanceof ExitError && error.code === want.commandExit
  }
  return (
    error instanceof DevsyError &&
    error.code === want.code &&
    error.exitCode === (want.exitCode ?? 0) &&
    error.message.includes(want.message ?? "")
  )
}

test("pool wait preserves client cancellation", async () => {
  const reason = new Error("caller cancelled")
  const client = new Client({ binary })
  await assert.rejects(
    client.poolWaitByRequest("builds", "request", {
      timeoutMs: 1500,
      signal: AbortSignal.abort(reason),
    }),
    (error) => error === reason,
  )
})

for (const item of cases) {
  test(item.name, async (t) => {
    const dir = await mkdtemp(join(tmpdir(), "devsy-conformance-"))
    t.after(() => rm(dir, { recursive: true, force: true }))
    await writeFile(join(dir, "replies.json"), JSON.stringify(item.replies))
    const env = { ...process.env, FAKE_DEVSY_DIR: dir } as Record<
      string,
      string
    >
    const client = new Client({ ...item.client, binary, env })
    const stderr: Buffer[] = []

    let result: unknown
    let failure: unknown
    try {
      result = await operations[item.operation](client, item.input, stderr)
    } catch (error) {
      failure = error
      if (error instanceof DevsyError && error.comparison) {
        result = comparisonCandidates(error.comparison)
      } else if (error instanceof DevsyError || error instanceof ExitError) {
        result = error.checkResult ?? error.matrixResult
      }
    }

    if (item.error) {
      assert.ok(failure && matches(failure, item.error), String(failure))
    } else {
      assert.ifError(failure)
    }
    const calls = await readFile(join(dir, "calls"), "utf8").catch(() => "")
    assert.deepEqual(
      calls
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line)),
      item.calls,
    )
    if (item.stderr !== undefined) {
      assert.equal(Buffer.concat(stderr).toString(), item.stderr)
    }
    if (item.result !== undefined) assert.deepEqual(result ?? null, item.result)
  })
}
