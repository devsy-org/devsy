# Devsy SDKs (experimental)

| Language | Package | Install once published |
| --- | --- | --- |
| [Go](go/README.md) | `github.com/devsy-org/devsy/sdk/go` | `go get github.com/devsy-org/devsy/sdk/go` |
| [TypeScript](typescript/README.md) | `@devsy-org/sdk` | `npm install @devsy-org/sdk` |
| [Python](python/README.md) | `devsy-sdk` | `pip install devsy-sdk` |

All three drive the installed `devsy` CLI and share the cases in
[conformance](conformance/README.md).

## Install from this repository

The packages are not on npm or PyPI yet. Until then, use them from the repository.

Go:

```sh
go get github.com/devsy-org/devsy/sdk/go@main
```

TypeScript (Node 22.18 or later):

```sh
git clone https://github.com/devsy-org/devsy
cd devsy/sdk/typescript && npm ci && npm run build
```

Then, in your project:

```sh
npm install /path/to/devsy/sdk/typescript
```

Python (3.10 or later):

```sh
pip install "devsy-sdk @ git+https://github.com/devsy-org/devsy#subdirectory=sdk/python"
```

## Verify a goal from a local Git ref

Use a local repository path and the exact goal ID to check the saved evidence
at `refs/devsy/goals/<id>/evidence`. This needs a CLI that supports
`devsy agent verify --from-git`. The SDK never falls back to folder verification.

| SDK | Call with delivery and commit requirements | Result flag |
| --- | --- | --- |
| Go | `client.VerifyGoalRef(ctx, repo, id, devsy.GoalRefOptions{RequireDelivered: true, RequireCommit: commit})` | `RequirementsMet` |
| Python | `client.verify_goal_ref(repo, id, require_delivered=True, require_commit=commit)` | `requirements_met` |
| TypeScript | `await client.verifyGoalRef(repo, id, { requireDelivered: true, requireCommit: commit })` | `requirementsMet` |

Both requirements are optional. The commit requirement takes a full lowercase
Git object ID (40 or 64 hex characters) and implies delivery. The result flag
is true only if the evidence matches and every requested requirement passes.
For example, an intact delivered record for a different commit still matches,
but its result flag is false. Without a delivery requirement, intact evidence
for a rejected goal can pass verification; check the outcome before treating it
as delivered.

An evidence mismatch is a verdict with problems. An unreadable or missing ref,
unsupported CLI, or invalid response is an error. The existing folder
verification methods do not change.

## Versions

The SDKs have their own version number, the same for all three, separate from the
CLI's. It stays at 0.x while the API can change.

Waiting for a named agent task needs a CLI that supports JSON output from
`devsy agent wait`.

Every SDK needs `devsy` 1.33.0 or later, and `compare` needs a CLI that has
`devsy agent compare`. With an older CLI, calls fail with the code `cli_too_old` and ask
you to update. Agent task calls need Devsy 1.35.0 or later. Read-only pool
queries need Devsy 1.38.0 or later and a running local Linux pool. Waiting for a
pool job's outcome needs Devsy 1.39.0 or later.

## Read the agent inbox

Use a CLI that supports `devsy inbox` with JSON output. The inbox shows the
latest agent task per workspace and older unanswered questions. It does not
start tasks, answer questions or approve changes.

| SDK | Read one group in one workspace |
| --- | --- |
| Go | `client.AgentInbox(ctx, devsy.AgentInboxOptions{Workspace: "repo", Group: devsy.AgentInboxWaiting})` |
| TypeScript | `await client.agentInbox({ workspace: "repo", group: "waiting" })` |
| Python | `client.agent_inbox(workspace="repo", group="waiting")` |

Omit the workspace to scan all local workspaces. Omit the group to see all
three groups: `waiting`, `review` and `working`. In Go, use
`devsy.AgentInboxOptions{}` for an unfiltered scan.

Each item carries its group, workspace, task name, status, task text, turn and
change counts. A waiting item can also include a question ID and options.
Check `Unreachable` in Go or `unreachable` in TypeScript and Python even when
there are no items. It lists workspaces the scan could not check, including
when you filter by group. A failed lookup for a named workspace or an invalid
CLI response is an error, not an empty queue.

## Preview workspace startup

Use a CLI that supports `devsy config plan --workspace-folder` with JSON output.
Pass a local folder and, if needed, a config path relative to that folder:

| SDK | Preview with an explicit config |
| --- | --- |
| Go | `client.WorkspaceStartupPlan(ctx, "./repo", devsy.WorkspaceStartupPlanOptions{Config: ".devcontainer/alternate.json"})` |
| TypeScript | `await client.workspaceStartupPlan("./repo", { config: ".devcontainer/alternate.json" })` |
| Python | `client.workspace_startup_plan("./repo", config=".devcontainer/alternate.json")` |

Leave out the config (use `devsy.WorkspaceStartupPlanOptions{}` in Go) to let
Devsy find it in the folder. The plan reports the declared source type, host
requirements, access and lifecycle steps in startup order. The `waitFor`
boundary includes the named step. It applies even when that step has no command.
The preview does not start a workspace, pull an image or run hooks, and it does
not return command bodies, environment values or mount paths. A missing folder,
CLI failure or invalid response returns or raises an error.

## Check a workspace's setup

Setup status needs a CLI with `devsy workspace setup-status`. Pass the workspace
name and the exact run ID from `workspace up`. The SDK exposes that ID on the
workspace returned by create or start when the CLI records setup history. If
there is no ID, there is no exact run to check. `latest` is not accepted.

| SDK | Check with a five-second wait |
| --- | --- |
| Go | `client.SetupStatus(ctx, workspace.Name, workspace.RunID, devsy.SetupStatusOptions{Timeout: 5 * time.Second})` |
| TypeScript | `await client.setupStatus(workspace.name, runId, { timeoutMs: 5000 })` |
| Python | `client.setup_status(workspace.name, run_id, wait_timeout_ms=5000)` |

In TypeScript, take `runId` from `workspace.runId` after checking it is defined.
In Python, check that `workspace.run_id` is not `None` before using it as
`run_id`. Go returns an empty `workspace.RunID` if the CLI supplies no ID.
Omit the wait or use zero to check once. A positive wait uses whole milliseconds
and never starts or stops setup.

Check `Passed` in Go or `passed` in TypeScript and Python. A valid nonpassing
verdict is returned normally, even though the CLI exits 1. It includes the
command and capture states, whether capture is complete, and the failed and
unresolved invocation IDs. A timeout, a failed lookup, or an invalid verdict
returns or raises an error. You can check again with the same ID without
restarting the workspace.

## Release

The version to release is in [VERSION](VERSION). Change it in a pull request when
the SDKs have changes to publish.

Each stable Devsy release starts the
[Publish SDKs](../.github/workflows/publish-sdk.yml) workflow from the release tag
once the repository variable `SDK_PUBLISH` is `true`. Until then the release skips
this step. A version that is already published is left alone, and a failure in
this workflow does not fail the Devsy release. You can also run the workflow by
hand from `main`.

The workflow tests and packs each SDK, installs each package in an empty project,
then:

- tags the Go module as `sdk/go/vX.Y.Z`
- publishes to PyPI with trusted publishing and attestations
- stages the package on npm with trusted publishing and provenance, for a
  maintainer to approve on npmjs.com

No registry token is stored in the repository.

## One-time setup

Do this after `devsy` 1.33.0 is released.

### GitHub

In the repository's Settings, Environments, create `pypi` and `npm`. Add yourself
as a required reviewer, and limit both to the `main` branch and `v*` tags.

### PyPI

1. Sign in at <https://pypi.org> and turn on two-factor authentication.
2. Open <https://pypi.org/manage/account/publishing/> and add a pending publisher
   for GitHub:
   - PyPI project name: `devsy-sdk`
   - Owner: `devsy-org`
   - Repository name: `devsy`
   - Workflow name: `publish-sdk.yml`
   - Environment name: `pypi`

A pending publisher does not reserve the name. It is yours after the first publish.

### npm

A package must exist before npm accepts a trusted publisher for it, so the first
version is published by hand.

1. Sign in at <https://www.npmjs.com> and turn on two-factor authentication.
2. Create a free organization named `devsy-org` at
   <https://www.npmjs.com/org/create>.
3. Remove the `"private": true` line from `sdk/typescript/package.json` and merge
   that change.
4. In a clean checkout of `main`, publish a first version, then discard the
   version change:

   ```sh
   go run ./hack/sdk_release --version 0.0.1
   cd sdk/typescript
   npm ci && npm run build
   npm login && npm publish --access public
   git checkout package.json ../python/pyproject.toml
   ```

5. On the package's Settings page, add a trusted publisher for GitHub Actions:
   organization `devsy-org`, repository `devsy`, workflow `publish-sdk.yml`,
   environment `npm`, allowing `npm stage publish` only.
6. Within two days, run the workflow from `main`, which publishes `0.1.0`. npm drops a trusted publisher
   that is not used in that time. Then approve the staged version on npmjs.com.
7. Under Publishing access, choose to require two-factor authentication and
   disallow tokens.

### Turn on publishing with releases

In Settings, Secrets and variables, Actions, Variables, set `SDK_PUBLISH` to
`true`.

### After the first release

Remove "not on PyPI yet" and "not published to npm yet" from the READMEs, and use
`go get github.com/devsy-org/devsy/sdk/go` in the Go README.
