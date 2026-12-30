# Devsy Python SDK (experimental)

Create devcontainer workspaces from Python, on any provider the Devsy CLI supports.
The API may change between releases. The package is not on PyPI yet.

It needs Python 3.10 or later, and the `devsy` CLI, 1.33.0 or later, with a
provider already added (`devsy provider add docker`).

Install it from the repository:

```sh
pip install "devsy-sdk @ git+https://github.com/devsy-org/devsy#subdirectory=sdk/python"
```

```python
from devsy_sdk import Client

client = Client()
workspace = client.create(
    "task-42", "https://github.com/devsy-org/devsy-provider-docker"
)
try:
    log = client.output(workspace.name, ["git", "log", "--oneline", "-1"])
finally:
    client.delete(workspace.name)
```

A runnable program is in [examples/quickstart.py](examples/quickstart.py):
`python examples/quickstart.py <source> <name>`.

## What you can do

| Call | Effect |
| --- | --- |
| `create` | Build a workspace from a repository URL, a folder or `image:<ref>`, and wait until it is ready |
| `start`, `stop`, `delete` | Change an existing workspace |
| `status`, `list` | Read state |
| `setup_status` | [Check the setup verdict for an exact `workspace.run_id`](../README.md#check-a-workspaces-setup) |
| `agent_inbox` | [Read the agent task queue, with optional workspace and group filters](../README.md#read-the-agent-inbox) |
| `workspace_startup_plan` | [Preview declared startup for a local folder and optional config](../README.md#preview-workspace-startup) |
| `exec`, `output` | Run a command, with separate stdin, stdout and stderr |
| `copy_to`, `copy_from` | Copy a file or folder in or out |
| `terminal` | Get the command and arguments for an interactive shell |

Errors from Devsy are `DevsyError` with a stable `code`; compare it with
`ErrorCode`. A command that runs and fails is an `ExitError`. Every call that runs
the CLI accepts `timeout` in seconds and raises `TimeoutError`. A timeout stops
the local `devsy` process; work already started in the workspace can continue.

`compare` runs several coding agents on one task, each in its own copy of a
local Git repository (experimental). `compare_status`, `compare_answer`,
`compare_diff`, `compare_keep`, and `compare_delete` work on the result. When a
candidate does not finish, `compare` raises a `DevsyError` whose `comparison`
holds the result.

Set `candidate_providers` to a mapping from candidate IDs to installed provider
names, for example `{"claude": "docker", "codex": "remote"}`. For multiple tries,
use IDs such as `claude-2`. Candidates without an override use the comparison's
`provider` option or the CLI default. `candidate.provider` is `None` if the CLI
did not report it. Overrides require a CLI that supports `--candidate-provider`.
A rejected mapping returns an error without retrying.

`agent_start` starts an agent that keeps working in a running workspace after the
call returns (experimental). `agent_status` reads how it goes, `agent_answer`
answers its question, `agent_diff` shows what it changed and `agent_keep` keeps the
result, with `branch` also as a git branch in your local repository, ready for
`devsy branch merge`.

To require a particular setup run, pass `setup=AgentSetupOptions(run_id=run_id,
timeout_ms=30000)` to `agent_start` (import `AgentSetupOptions` from `devsy_sdk`).
Omit `setup` for the previous unguarded behavior. The optional nonnegative timeout
is in milliseconds; zero checks once. Use an exact run ID, not `latest`, and a
CLI and workspace helper that support the setup gate. Failures, including an old
helper or refused setup, are raised without retrying.

`AgentTask.turn` is the observed turn number and `AgentTask.exit_code` is the
agent process exit code. Both are `None` when the CLI does not report them.
Check `status` before acting. A task can still need an answer when its
process exits with `0`.

## Fork a workspace

Import `ForkOptions` from `devsy_sdk` and call
`client.fork(ForkOptions(source=source, id=new_id, provider=provider, folder=folder, commit=commit))`
with a running source, an unused workspace ID, and a new local folder whose parent
already exists. Supply an installed target provider and the source's full lowercase
40- or 64-character Git commit ID. The SDK resolves relative folders from the
caller's working directory and checks the returned ID, provider, folder and commit.
Use a CLI that supports `devsy workspace fork --result-format=json`. The SDK
raises CLI errors without retrying; a failed startup can leave the checkout behind.

## Recheck a saved candidate

```python
result = client.compare_check(
    "demo", "a", provider="incus", test_command="make test", check_timeout_ms=120_000
)
```

This runs the test command against the saved tree in a fresh workspace on the
named provider. It does not rerun the agent or keep a branch. Omit
`check_timeout_ms` or set it to zero to use the CLI default. The separate
`timeout` limits the local CLI process in seconds. The result identifies the
comparison, candidate, tree and provider, and reports `passed`.

A failed check raises a CLI error (`DevsyError` or `ExitError`) whose
`check_result` can contain a result with `passed=False`. If the CLI cannot run
the check, or its reply is invalid or does not match the request, there is no
result. The SDK does not retry. This needs a CLI that supports JSON
`devsy agent compare check`.

## Check a reviewed candidate across providers

```python
result = client.compare_matrix(
    "demo",
    "a",
    require_tree=reviewed_tree,
    providers=["incus", "docker"],
    test_command="make test",
    parallel=2,
    check_timeout_ms=120_000,
)
```

Use the full Git tree ID you reviewed. Supply 1–16 initialized providers in the
order you want them returned. `parallel` limits concurrent checks (1–16) and
`check_timeout_ms` applies to each provider. Zero uses the CLI defaults for both.
The separate `timeout` limits the CLI process in seconds.

On a nonzero CLI exit, catch `DevsyError` or `ExitError` and read `matrix_result`
for a validated verdict with `passed=False`, if available. Each target reports
`ran` and `passed`. The SDK makes one call, with no retries. This needs a CLI
with JSON `devsy agent compare matrix` support.

## Verify a goal

`client.verify_goal(dir)` checks that the record of a `devsy agent run` still
matches the evidence in `dir` (experimental, Devsy 1.39.0 or later). A mismatch is
a result, not an error. Treat a change as delivered only if `matches` is true and
`outcome` is `delivered`.

## Wait for a named task

`client.agent_wait(workspace, name, timeout=60)` returns the observed `AgentTask`.
Check `status`: a failed, stopped or interrupted task and a sign-in request
are all results. For a waiting task, read `question` and pass `question_id` to
`agent_answer`. A missing or mismatched result raises an error. The optional
timeout is in seconds and stops the wait without stopping the agent. The CLI
must support JSON output from `devsy agent wait`.

## Discard a reviewed change

After showing the review and obtaining explicit approval to discard, call
`client.agent_discard_reviewed(workspace, name, review_id=review.id)` with a
nonblank review ID. The `AgentDiscardReceipt` confirms the same workspace and
named task were discarded. A stale review, an old helper or an invalid receipt
raises an error; the SDK never retries without the guard. Review again and obtain
new approval if the task or its files changed. This needs JSON
`devsy agent discard --review-id` support.

## Keep a reviewed change

`client.agent_review(workspace, name)` returns an `AgentReview` with the named
task's `state`, its `diff`, and an optional `id`. Show the diff before asking for
approval. If `id` is `None`, the review is not eligible for keep.

After approval, call `client.agent_keep_reviewed(workspace, name, review_id=review.id)`
with the same task name. The method also accepts `branch` and `source`. An empty
ID is rejected before the CLI runs. If the task or its files changed, review the
new diff and obtain approval again. The SDK raises the CLI error without
retrying. `agent_keep` remains unguarded.

This flow requires a CLI that supports JSON `devsy agent review` and
`devsy agent keep --review-id`.

## Inspect a local pool

`client.pool_list("builds")` returns `sessions` in CLI order and a `truncated`
flag. Pass a session's `id` to `client.pool_status("builds", id)`. Check
`end_reason` and `exit_code` for the job outcome. A code of `None` means none
was recorded. `state` tracks workspace cleanup separately.

These read-only calls require Devsy 1.38.0 or later and a running experimental
pool on the same Linux host, under the same user.

If you stored only the request key you submitted with, use
`client.pool_status_by_request("builds", key)`. It reads status and never
submits work.

Use `client.pool_wait("builds", id)` to wait for a session, or
`client.pool_wait_by_request("builds", key)` if you stored the request key. Both
require Devsy 1.39.0 or later and return a `PoolSession`. If the job exits 7,
`exit_code` is 7 and the call succeeds. If the CLI cannot find the job or the
wait times out, the call raises an error instead.

Pass `wait_timeout_ms=1500` to give the CLI 1.5 seconds. Use whole milliseconds;
zero or omission leaves the CLI wait unlimited. The separate `timeout` argument
still limits the local CLI process in seconds and raises `TimeoutError`. Waiting
or timing out does not submit or cancel the job.

## Security

The defaults and limits are the same as in the
[Go SDK](../go/README.md#security): logins, the GPG agent and the signing key are
not shared unless you set `share_host_credentials`; only create workspaces from
sources you trust; `env` values are visible in the process list; and `copy_from`
skips links and everything under `.git`.
Set `trust_source` to let a source run commands on your computer.

## Test

```sh
uv run ruff check . && uv run ruff format --check . && uv run mypy
uv run pytest
DEVSY_SDK_E2E_BINARY=/path/to/devsy uv run pytest tests/test_e2e.py
```

All SDKs run the shared cases in [../conformance](../conformance/README.md).
