# Devsy Go SDK (experimental)

Create devcontainer workspaces from Go, on any provider the Devsy CLI supports.
The API may change between releases.

```sh
go get github.com/devsy-org/devsy/sdk/go@main
```

It needs the `devsy` CLI, 1.33.0 or later, with a provider already added
(`devsy provider add docker`).

```go
client, err := devsy.New(devsy.Options{})
if err != nil {
	return err
}
workspace, err := client.Create(ctx, devsy.CreateOptions{
	Name:   "task-42",
	Source: "https://github.com/devsy-org/devsy-provider-docker",
})
if err != nil {
	return err
}
defer client.Delete(ctx, workspace.Name, devsy.DeleteOptions{})

out, err := client.Output(ctx, workspace.Name, "git", "log", "--oneline", "-1")
```

Import it as `devsy "github.com/devsy-org/devsy/sdk/go"`. A runnable program is in
[examples/quickstart](examples/quickstart/main.go).

## What you can do

| Call | Effect |
| --- | --- |
| `Create` | Build a workspace from a repository URL, a folder or `image:<ref>`, and wait until it is ready |
| `Start`, `Stop`, `Delete` | Change an existing workspace |
| `Status`, `List` | Read state |
| `WorkspaceStartupPlan` | Preview a local folder without running hooks or starting a workspace. Pass `WorkspaceStartupPlanOptions{Config: ".devcontainer/alternate.json"}` or leave `Config` empty for automatic discovery. |
| `SetupStatus` | [Check the setup verdict for an exact `Workspace.RunID`](../README.md#check-a-workspaces-setup) |
| `AgentInbox` | [Read the agent task queue, with optional workspace and group filters](../README.md#read-the-agent-inbox) |
| `Exec`, `Output` | Run a command, with separate stdin, stdout and stderr |
| `CopyTo`, `CopyFrom` | Copy a file or folder in or out |
| `Terminal` | Get an `*exec.Cmd` for an interactive shell |

Errors from Devsy are `*devsy.Error` with a stable `Code`; use `errors.Is` with
`ErrNotFound`, `ErrNotRunning`, `ErrExists`, `ErrUntrusted` and `ErrCLITooOld`. A command that runs
and fails is an `*devsy.ExitError`.

Canceling the context stops the local `devsy` process. Work already started in the
workspace or on the provider can continue, so check `Status` before retrying.

`Compare` runs several coding agents on one task, each in its own copy of a
local Git repository (experimental). `CompareStatus`, `CompareAnswer`,
`CompareDiff`, `CompareKeep`, and `CompareDelete` work on the result. When a
candidate does not finish, `Compare` returns the comparison and an error.

Set `CompareOptions.CandidateProviders` to a map from candidate IDs to installed
provider names, for example `map[string]string{"claude": "docker", "codex": "remote"}`.
For multiple tries, use IDs such as `claude-2`. Candidates without an override
use `CompareOptions.Provider` or the CLI default. `Candidate.Provider` is empty
if the CLI did not report it. Overrides require a CLI that supports
`--candidate-provider`. A rejected mapping returns an error without retrying.

`AgentStart` starts an agent that keeps working in a running workspace after the
call returns (experimental). `AgentStatus` reads how it goes, `AgentAnswer`
answers its question, `AgentDiff` shows what it changed and `AgentKeep` keeps the
result, with `Branch` also as a git branch in your local repository, ready for
`devsy branch merge`.

To require a particular setup run, set `Setup: &devsy.AgentSetupOptions{RunID: runID, Timeout: 30 * time.Second}`
in `AgentStartOptions`. Omit `Setup` for the previous unguarded behavior. The
optional `time.Duration` must be a nonnegative whole number of milliseconds. Zero checks once. Use an exact
run ID, not `latest`, and a CLI and workspace helper that support the setup gate.
Failures, including an old helper or refused setup, are returned without retrying.

`AgentTask.Turn` is the observed turn number and `AgentTask.ExitCode` is the
agent process exit code. Both are `*int` and are `nil` when the CLI does not
report them. Check `Status` before acting. A task can still need an answer
when its process exits with `0`.

## Fork a workspace

Call `client.Fork(ctx, devsy.ForkOptions{Source: source, ID: newID, Provider: provider, Folder: folder, Commit: commit})`
with a running source, an unused workspace ID, and a new local folder whose parent
already exists. Supply an installed target provider and the source's full lowercase
40- or 64-character Git commit ID. The SDK resolves relative folders from the
caller's working directory and checks the returned ID, provider, folder and commit.
Use a CLI that supports `devsy workspace fork --result-format=json`. The SDK
returns CLI errors without retrying; a failed startup can leave the checkout behind.

## Recheck a saved candidate

```go
result, err := client.CompareCheck(ctx, "demo", "a", devsy.CompareCheckOptions{
	Provider:    "incus",
	TestCommand: "make test",
	Timeout:     2 * time.Minute,
})
```

This runs the test command against the saved tree in a fresh workspace on the
named provider. It does not rerun the agent or keep a branch. A zero `Timeout`
uses the CLI default. The result identifies the comparison, candidate, tree and
provider, and reports `Passed`.

A failed check can return `result.Passed == false` alongside a CLI error. If the
CLI cannot run the check, or its reply is invalid or does not match the request,
there is no result. Treat the check as passed only if `err == nil`. The SDK does
not retry. This needs a CLI that supports JSON `devsy agent compare check`.

## Check a reviewed candidate across providers

```go
result, err := client.CompareMatrix(ctx, "demo", "a", devsy.CompareMatrixOptions{
	RequireTree: reviewedTree,
	Providers:   []string{"incus", "docker"},
	TestCommand: "make test",
	Parallel:    2,
	Timeout:     2 * time.Minute,
})
```

Use the full Git tree ID you reviewed. Supply 1–16 initialized providers in the
order you want them returned. `Parallel` limits concurrent checks (1–16) and
`Timeout` applies to each provider. Zero uses the CLI defaults for both.

A nonzero CLI exit can return a validated `result` with `Passed == false`
alongside `err`. Each target reports `Ran` and `Passed`. Check `err` before
using a pass. The SDK makes one call, with no retries. This needs a CLI with
JSON `devsy agent compare matrix` support.

## Verify a goal

`client.VerifyGoal(ctx, dir)` checks that the record of a `devsy agent run` still
matches the evidence in `dir` (experimental, Devsy 1.39.0 or later). A mismatch is
a result, not an error. Treat a change as delivered only if `Matches` is true and
`Outcome` is `delivered`.

## Wait for a named task

`client.AgentWait(ctx, workspace, name)` returns the observed `AgentTask`.
Check `Status`: a failed, stopped or interrupted task and a sign-in request
are all results. For a waiting task, read `Question` and pass `QuestionID` to
`AgentAnswer`. A missing or mismatched result returns an error. Canceling
`ctx` stops the wait without stopping the agent. The CLI must support JSON
output from `devsy agent wait`.

## Keep a reviewed change

`client.AgentReview(ctx, workspace, name)` returns an `AgentReview` with the
named task's state, its `Diff`, and an optional `ID`. Show the diff before
asking for approval. If `ID` is `nil`, the review is not eligible for keep.

After approval, call `client.AgentKeepReviewed(ctx, workspace, *review.ID, opts)`
with `opts.Name` set to the same task name. `AgentKeepOptions` also accepts
`Branch` and `Source`. An empty ID is rejected before the CLI runs. If the task
or its files changed, review the new diff and obtain approval again. The SDK
returns the CLI error without retrying. `AgentKeep` remains unguarded.

This flow requires a CLI that supports JSON `devsy agent review` and
`devsy agent keep --review-id`.

## Discard a reviewed change

After displaying the review and obtaining explicit approval to discard, call
`client.AgentDiscardReviewed(ctx, workspace, name, *review.ID)`. It requires a
nonblank review ID and returns an `AgentDiscardReceipt` only when the CLI
confirms the same workspace and task were discarded. A stale review, an old
helper or an invalid receipt is an error; the SDK never retries without the guard.
Review again and obtain new approval if the task or its files changed. This needs
JSON `devsy agent discard --review-id` support.

## Inspect a local pool

`client.PoolList(ctx, "builds")` returns `Sessions` in CLI order and a `Truncated`
flag. Pass a session's `ID` to `client.PoolStatus(ctx, "builds", id)`. Check
`EndReason` and `ExitCode` for the job outcome. A nil code means none was
recorded. `State` tracks workspace cleanup separately.

If you stored only the request key you submitted with, use
`client.PoolStatusByRequest(ctx, "builds", key)`. It reads status and never
submits work.

These read-only calls require Devsy 1.38.0 or later and a running experimental
pool on the same Linux host, under the same user.

Use `client.PoolWait(ctx, "builds", id, opts)` to wait for a session, or
`client.PoolWaitByRequest(ctx, "builds", key, opts)` if you stored the request
key. Both require Devsy 1.39.0 or later and return a `*PoolSession`. If the job
exits 7, `ExitCode` points to 7 and the call succeeds. If the CLI cannot find the
job or the wait times out, the call returns an error instead.

Set `opts` to `devsy.PoolWaitOptions{Timeout: 1500 * time.Millisecond}` to give the CLI 1.5 seconds.
Use whole milliseconds; zero (the default) leaves the CLI wait unlimited.
A context deadline or cancellation still stops the local CLI process. Neither
kind of timeout changes the job, and waiting never submits or cancels it.

## Security

By default the SDK asks the CLI not to share your git or registry logins, GitHub
CLI token, GPG agent or git signing key with a workspace. Set
`ShareHostCredentials` to forward them as the CLI normally does.

The CLI's `--no-host-credentials` applies to the command it is given. An SSH entry
written by `devsy workspace up` does not carry it, so a later `ssh <name>.devsy`
forwards logins as usual. The SDK never writes SSH entries.

A `devcontainer.json` can ask to run commands on your computer
(`initializeCommand`), read your environment variables or mount host folders.
`Create` and `Start` refuse such a source with `ErrUntrusted` unless you set
`TrustSource`, which also records the source as trusted for the CLI and desktop
app. A refused `Create` removes the workspace it started.

`CopyFrom` treats the workspace as untrusted: it never writes outside the
destination, and it skips links and everything under `.git`, so a workspace cannot
plant git hooks or settings in a folder on your computer.

`Command.Env` and `CreateOptions.Env` are passed as command arguments, visible to
other users of this computer. `CreateOptions.Env` is also saved as plain text. Do
not put secrets in them.

## Design

The SDK runs the installed CLI instead of importing Devsy's Go packages.

- The module has no dependencies. Devsy itself has hundreds.
- The CLI you already use does the work, so workspaces, providers and settings are
  the same ones you see in the terminal and the desktop app.
- The CLI's JSON output and error codes are a smaller contract to keep stable than
  its internal packages.

There is also a [TypeScript SDK](../typescript/README.md). Both are held to the
same [cases](../conformance/README.md).

Related pieces: `devsy mcp` serves coding agents, this SDK serves programs, and
[devsy-runtime-sdk](https://github.com/devsy-org/devsy-runtime-sdk) is the other
direction, for writing new runtimes that Devsy launches.

## Other languages

Run the CLI with `--result-format=json --no-status --no-host-credentials`.

| Command | Output |
| --- | --- |
| `workspace up <source> --id <name> --ide none --ssh-configure=false --require-trust` | A `"kind":"result"` line on stdout |
| `workspace status <name>` | An object with `state` |
| `workspace list` | An array of workspaces |
| `workspace ssh <name> --no-start --agent-forwarding=false --start-services=false --command <cmd>` | The command's own stdin, stdout, stderr and exit status |
| `workspace stop <name>`, `workspace delete <name>` | Exit status |

A failure writes a `"kind":"error"` line with `code`, `message` and `hint` as the
last line of stderr.

## Test

```sh
go test ./...
DEVSY_SDK_E2E_BINARY=/path/to/devsy go test -run Lifecycle .
```
