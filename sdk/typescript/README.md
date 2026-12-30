# Devsy TypeScript SDK (experimental)

Create devcontainer workspaces from Node, on any provider the Devsy CLI supports.
The API may change between releases. The package is not published to npm yet.

It needs Node 22.18 or later, and the `devsy` CLI, 1.33.0 or later, with a
provider already added (`devsy provider add docker`).

Build it from a checkout of this repository, then install the folder in your
project:

```sh
git clone https://github.com/devsy-org/devsy
cd devsy/sdk/typescript && npm ci && npm run build
```

```sh
npm install /path/to/devsy/sdk/typescript
```

```ts
import { Client } from "@devsy-org/sdk"

const client = new Client()
const workspace = await client.create({
  name: "task-42",
  source: "https://github.com/devsy-org/devsy-provider-docker",
})
try {
  const log = await client.output(workspace.name, ["git", "log", "--oneline", "-1"])
} finally {
  await client.delete(workspace.name)
}
```

A runnable program is in [examples/quickstart.ts](examples/quickstart.ts):
`node examples/quickstart.ts <source> <name>`.

## What you can do

| Call | Effect |
| --- | --- |
| `create` | Build a workspace from a repository URL, a folder or `image:<ref>`, and wait until it is ready |
| `start`, `stop`, `delete` | Change an existing workspace |
| `status`, `list` | Read state |
| `setupStatus` | [Check the setup verdict for an exact `workspace.runId`](../README.md#check-a-workspaces-setup) |
| `agentInbox` | [Read the agent task queue, with optional workspace and group filters](../README.md#read-the-agent-inbox) |
| `workspaceStartupPlan` | [Preview declared startup for a local folder and optional config](../README.md#preview-workspace-startup) |
| `exec`, `output` | Run a command, with separate stdin, stdout and stderr |
| `copyTo`, `copyFrom` | Copy a file or folder in or out |
| `terminal` | Get the command and arguments for an interactive shell |

Errors from Devsy are `DevsyError` with a stable `code`; compare it with
`ErrorCode`. A command that runs and fails is an `ExitError`. Every call that runs
the CLI accepts an `AbortSignal` as `signal`. Aborting stops the local `devsy`
process; work already started in the workspace can continue.

`compare` runs several coding agents on one task, each in its own copy of a
local Git repository (experimental). `compareStatus`, `compareAnswer`,
`compareDiff`, `compareKeep`, and `compareDelete` work on the result. When a
candidate does not finish, `compare` throws a `DevsyError` whose `comparison`
holds the result.

Set `candidateProviders` to a map from candidate IDs to installed provider names,
for example `{ claude: "docker", codex: "remote" }`. For multiple tries, use IDs
such as `claude-2`. Candidates without an override use the comparison's `provider`
option or the CLI default. `candidate.provider` is `undefined` if the CLI did not
report it. Overrides require a CLI that supports `--candidate-provider`.
A rejected mapping returns an error without retrying.

`agentStart` starts an agent that keeps working in a running workspace after the
call returns (experimental). `agentStatus` reads how it goes, `agentAnswer`
answers its question, `agentDiff` shows what it changed and `agentKeep` keeps the
result, with `branch` also as a git branch in your local repository, ready for
`devsy branch merge`.

To require a particular setup run, pass `setup: { runId, timeoutMs: 30000 }` in
`agentStart` options. Omit `setup` for the previous unguarded behavior. The optional
nonnegative timeout is in milliseconds; zero checks once. Use an exact run ID,
not `latest`, and a CLI and workspace helper that support the setup gate. Failures,
including an old helper or refused setup, are thrown without retrying.

`AgentTask.turn` is the observed turn number and `AgentTask.exitCode` is the
agent process exit code. Both are `undefined` when the CLI does not report them.
Check `status` before acting. A task can still need an answer when its
process exits with `0`.

## Fork a workspace

Call `await client.fork({ source, id, provider, folder, commit, signal })` with a
running source, an unused workspace ID, and a new local folder whose parent already
exists. Supply an installed target provider and the source's full lowercase 40- or
64-character Git commit ID. The SDK resolves relative folders from the caller's
working directory and checks the returned ID, provider, folder and commit.
Use a CLI that supports `devsy workspace fork --result-format=json`. The SDK
throws CLI errors without retrying; a failed startup can leave the checkout behind.

## Recheck a saved candidate

```ts
const result = await client.compareCheck("demo", "a", {
  provider: "incus",
  testCommand: "make test",
  timeoutMs: 120_000,
})
```

This runs the test command against the saved tree in a fresh workspace on the
named provider. It does not rerun the agent or keep a branch. Omit `timeoutMs` or
set it to zero to use the CLI default. The result identifies the comparison,
candidate, tree and provider, and reports `passed`.

A failed check rejects with a CLI error (`DevsyError` or `ExitError`) whose
`checkResult` can contain a result with `passed: false`. If the CLI cannot run
the check, or its reply is invalid or does not match the request, there is no
result. The SDK does not retry. This needs a CLI that supports JSON
`devsy agent compare check`.

## Check a reviewed candidate across providers

```ts
const result = await client.compareMatrix("demo", "a", {
  requireTree: reviewedTree,
  providers: ["incus", "docker"],
  testCommand: "make test",
  parallel: 2,
  timeoutMs: 120_000,
})
```

Use the full Git tree ID you reviewed. Supply 1–16 initialized providers in the
order you want them returned. `parallel` limits concurrent checks (1–16) and
`timeoutMs` applies to each provider. Zero uses the CLI defaults for both.

On a nonzero CLI exit, catch `DevsyError` or `ExitError` and read `matrixResult`
for a validated verdict with `passed: false`, if available. Each target reports
`ran` and `passed`. The SDK makes one call, with no retries. This needs a CLI
with JSON `devsy agent compare matrix` support.

## Verify a goal

`client.verifyGoal(dir)` checks that the record of a `devsy agent run` still
matches the evidence in `dir` (experimental, Devsy 1.39.0 or later). A mismatch is
a result, not an error. Treat a change as delivered only if `matches` is true and
`outcome` is `delivered`.

## Wait for a named task

`await client.agentWait(workspace, name, { signal })` returns the observed
`AgentTask`. Check `status`: a failed, stopped or interrupted task and a sign-in
request are all results. For a waiting task, read `question` and pass
`questionId` to `agentAnswer`. A missing or mismatched result throws an error.
Aborting `signal` stops the wait without stopping the agent. The CLI must
support JSON output from `devsy agent wait`.

## Discard a reviewed change

After showing the review and obtaining explicit approval to discard, call
`await client.agentDiscardReviewed(workspace, { name, reviewId: review.id })`
with a nonblank review ID. The `AgentDiscardReceipt` confirms the same workspace
and named task were discarded. A stale review, an old helper or an invalid
receipt throws an error; the SDK never retries without the guard. Review again and
obtain new approval if the task or its files changed. This needs JSON
`devsy agent discard --review-id` support.

## Keep a reviewed change

`await client.agentReview(workspace, name)` returns an `AgentReview` with the
named task's `state`, its `diff`, and an optional `id`. Show the diff before
asking for approval. If `id` is `undefined`, the review is not eligible for keep.

After approval, call `await client.agentKeepReviewed(workspace, { name, reviewId: review.id })`
with the same task name. The options also accept `branch` and `source`. An empty
ID is rejected before the CLI runs. If the task or its files changed, review the
new diff and obtain approval again. The SDK throws the CLI error without
retrying. `agentKeep` remains unguarded.

This flow requires a CLI that supports JSON `devsy agent review` and
`devsy agent keep --review-id`.

## Inspect a local pool

`await client.poolList("builds")` returns `sessions` in CLI order and a `truncated`
flag. Pass a session's `id` to `await client.poolStatus("builds", id)`. Check
`endReason` and `exitCode` for the job outcome. An undefined code means none
was recorded. `state` tracks workspace cleanup separately.

These read-only calls require Devsy 1.38.0 or later and a running experimental
pool on the same Linux host, under the same user.

If you stored only the request key you submitted with, use
`client.poolStatusByRequest("builds", key)`. It reads status and never submits
work.

Use `await client.poolWait("builds", id, options)` to wait for a session, or
`await client.poolWaitByRequest("builds", key, options)` if you stored the
request key. Both require Devsy 1.39.0 or later and return a `PoolSession`.
If the job exits 7, `exitCode` is 7 and the call succeeds. If the CLI cannot find
the job or the wait times out, the call rejects instead.

Set `options` to `{ timeoutMs: 1500 }` to give the CLI 1.5 seconds. Use whole
milliseconds; zero or omission leaves the CLI wait unlimited. You can still
pass an `AbortSignal` as `signal` to stop the local CLI process. Waiting,
timing out and aborting do not submit or cancel the job.

## Security

The defaults and limits are the same as in the
[Go SDK](../go/README.md#security): logins, the GPG agent and the signing key are
not shared unless you set `shareHostCredentials`; only create workspaces from
sources you trust; `env` values are visible in the process list; and `copyFrom`
skips links and everything under `.git`.
Set `trustSource` to let a source run commands on your computer.

## Test

```sh
npm run check
npm test
DEVSY_SDK_E2E_BINARY=/path/to/devsy node --test test/e2e.test.ts
```

All SDKs run the shared cases in [../conformance](../conformance/README.md).
