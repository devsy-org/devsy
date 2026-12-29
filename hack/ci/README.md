# hack/ci

Go code that runs the PR workflow's tests. `.github/workflows/pr-ci.yml` only
connects GitHub Actions steps: checkout, caches, and artifacts. The manifest
and subcommands here decide which tests exist, where they run, and how.

## Test tiers

[`suites.yaml`](suites.yaml) is the only manifest.

| Tier | Contents | Runs | Defined by |
| --- | --- | --- | --- |
| `unit` | Go tests that need no running workspace | `go run ./hack/ci unit` or `mise run cli:test` | `unit.steps` |
| `e2e`, group `unprivileged` | Ginkgo suites that run as the runner user | `ci e2e run` | `e2e.suites` |
| `e2e`, group `integration` | Ginkgo suites that need a container runtime. Linux runs them with sudo unless a suite sets `privileged: false`. | `ci e2e run` | `e2e.suites` |
| `e2e`, group `microsandbox` | MicroSandbox suites | `devsy-ci-microsandbox run` | `e2e.suites` |

`ci unit` runs every step that applies to the current OS. The `Unit Tests` job
runs it on each runner in `unit.runners`. The workflow builds one job matrix per
e2e group from `e2e.suites`.

A runner with `shards: N` becomes N parallel jobs. Each runs `ci unit --shard
I/N`: the discovered packages are split by weight (`unit.package_base_seconds`
plus `unit.package_seconds`), and steps with fixed package lists run on shard 1.
Every unit job adds its slowest packages to the job summary. Copy those times
into `unit.package_seconds` when the split drifts; a stale entry only
unbalances the shards. When a package directory is removed or renamed, remove
its entry too: `TestRealManifestWeightsNameRealPackages` fails on an entry for
a directory that is gone. A shard with no discovered packages skips the step
and runs no tests. Sharded jobs keep one Go cache per shard.
`shards_without_race: M` uses M jobs instead on a run without the race detector.

A pull request that changes Go code under `cmd`, `internal` or `pkg` that no
suite lists in its `paths` runs the `pr_smoke` suites, as a `core_paths` change
does.

## Shared jobs

Suites with the same runner setup share a job. Each suite has `seconds`, its
measured test time, and `e2e.job_seconds` is how much of it one job takes. The
longest jobs are listed first so they start first. A suite with `host_setup`
keeps a job of its own.

A shared job runs every suite even after one fails, names each failed suite in an
error annotation, and lists them in the job summary. Run one suite alone with
`gh workflow run pr-ci.yml --ref <branch> -f suite=<label>`.

## Change selection

`components.yaml` says which non-e2e jobs a change needs. Each component lists
the workflow `jobs` it gates, `paths` globs, and `packages`: Go directories
whose imports, tests included, are read from `go list`. A change under
`full_run` selects everything, as does a changed-file list that cannot be read. A
component whose imports cannot be resolved is selected. `ci changes`
prints the workflow outputs, and `ci explain` says why each component and e2e
suite would run or be skipped for your branch:

```sh
go run ./hack/ci explain --base origin/main
```

To add a component, add an entry to `components.yaml`, an output to the
`changes` job and the job that reads it.

Pushes to main and manual workflow runs use `--mode=full`. They run every
suite whose required secret is available and build Linux, macOS, and Windows
binaries.

A push to main can skip the Go, e2e, and microsandbox jobs. `ci scope` compares
the pushed commit with the previous main commit. When that diff is one commit
and every changed file matches `selection.light_run_paths` and none matches
`selection.light_run_excludes`, the `changes` job reports every path output
as false. The previous main commit must also have a finished, uncancelled run
(`success` or `failure`), because pushes to main share one concurrency group
and a newer push replaces an older run that is still waiting. Anything else,
including a force push, a push of several commits, a missing previous SHA, a
cancelled previous run, a git or API error, runs in full. The excludes list
files a Go test or a CI job reads (`install.sh`, the microsandbox docs page, `AGENTS.md`,
the licenses file) and Markdown inside the Go trees. Scheduled runs (nightly)
and manual runs always run in full. Pre-commit still runs on every push.

GitHub does not promise that a waiting main run is replaced in push order, so
an older push's run can replace the run of the newest commit. `ci ensure-tip
--sha SHA` runs in the `Main Tip Run` job of every push run. When SHA is not
main's tip and the tip has no run that was not cancelled, it starts a manual
run for the tip, which always runs in full. Any run that does start repeats the
check, so the tip is covered whatever the order was.

Pull requests use `--mode=pr --changed-files FILE`. The file contains one
repository-relative path per line. Paths in `selection.full_run_paths` select
every suite. Paths in `selection.core_paths` and `selection.smoke_run_paths`
select the 13 suites marked `pr_smoke` plus suites with a matching `paths`
entry. Other changes select only suites with a matching entry.

`smoke_run_paths` lists the files that change how CI runs but not what a suite
tests: the workflow, the actions and `hack/ci` itself. Editing the selection
code (`select.go`, `matrix.go`) therefore runs the smoke suites, and the
`full` paths filter in the workflow still runs the planner's unit tests. The
main push and nightly runs are the backstop for the suites a CI-only pull
request skips.

The plan job reads the changed paths from the checked-out merge commit
(`git diff -z` against its first parent, which `--changed-files` accepts as
NUL-separated names) and passes that parent as `--base-sha`, so a rerun plans
for the revision it tests. On a pull request the e2e jobs run exactly when that
plan selects suites, and `ci success` rejects skipping a non-empty matrix; the
live Go filter only decides for pushes and other events. `--pr-number` and
`--repo` let the planner read the labels. A pull request with the `full-e2e`
label selects every suite, even when no Go file changed. The label is read when
the plan job runs, so add it before the run starts or rerun the workflow after
adding it.
When the pull request edits `suites.yaml`, the planner resolves the base
commit's manifest and also selects every suite whose resolved entry differs,
which includes a changed group default. The order of a suite's `paths` does not
count as an edit. If the labels or the base manifest cannot be read, every suite
runs.

Patterns support `*` within one path segment and `**` across zero or more
segments.

Changes under `e2e/cmd/` are shared CI dependencies and select the full matrix.

The build matrix follows selected suites. Every E2E run needs the Linux
binary, including Windows runs that inject it into containers. Windows
suites also need a Windows build. MicroSandbox suites enable the provider
build on Linux. Full-run paths retain all three build runners, and a change
under `smoke_run_paths` adds the Darwin build to the Linux one. Unmatched
changes produce empty E2E and build matrices. Unit test runners are unchanged.

`ci success` accepts conditional skips only when successful change detection
and planning provide valid outputs that explain them. Missing or failed
planning, invalid outputs, and unexpectedly skipped required jobs fail the
gate. `mask-scan` runs only on pull requests, so `ci success` accepts its skip
only when `GITHUB_EVENT_NAME` is set and is not `pull_request`. A skip on a
pull request, or with no event, and any failure fail the gate.

Confirmed macOS runner-acquisition failures receive up to five retries per head; superseded runs, runs a person cancelled and test failures do not qualify.
The recovery workflow reruns failed jobs so CI Success evaluates the recovered attempt.
It watches the Pull Request and Release workflows.

A unit runner with `optional_without_runner: true` in `suites.yaml` does not
block a pull request or main push when GitHub gives its job no runner: `ci
success` passes with a warning and the recovery workflow leaves the job alone.
A test that ran and failed still blocks, and nightly and manual runs stay
strict. It is set for macOS while hosted runners are short. Delete the line to
make those jobs required again.

`skip_on_pull_request_and_push: true` on a unit runner leaves its jobs out of
pull request and main push runs altogether, including the desktop build for the
same runner label in `desktop_builds`. Nightly, manual and release runs keep
them. It is set for macOS while hosted runners are short; delete the line to run
those jobs again.

## Adding tests

- **Go unit test in an ordinary package**: no change. The `packages` step finds
  every package outside `test/` and `e2e/` on Linux and macOS.
- **Go test under `test/` or `e2e/` that must run as a unit test**: add its
  package to a `unit.steps` entry. List packages that stay out in
  `unit.excluded` with a reason.
- **Go test that must run on Windows**: discovery skips Windows. List its
  packages in a `unit.steps` entry with `os: [windows]`.
- **Ginkgo spec**: add its label to `e2e.suites` and choose a `group`. Set only
  the fields that differ from the group defaults, such as `runner`,
  `test_timeout`, `install_kind`, `install_podman`, `requires_secret`, and
  `host_setup`. Add `paths` for the suite's test files and product dependencies.
  Set `pr_smoke` only for the shared core smoke tier. List labels that PR CI
  must not select directly in
  `e2e.ungated` with a reason. These include sub-labels exercised by gated
  suites and labels run manually or by another workflow.

Windows podman suites set `job_timeout_minutes` to 12 (14 for `up-docker-wsl`).
Healthy jobs take 3.5 to 8.6 minutes, so a longer limit only delays the
cancel and rerun of a hung runner. A hung WSL2 setup step must still run more
than `wedgeStepOverrun` when the limit cancels it. A cancelled pull request run
is retried for such a hang only when the job annotation says the time limit
ended it. The test counts the retry
step that docker-wsl runtime suites start after the first attempt times out.
If a healthy Windows job ever runs past 10 minutes, raise its limit instead of
rerunning.

Keep suite paths aligned with implementation packages when code moves.
Include runtime helpers such as `internal/dockerinstall/**`, not only provider wrappers.
Include direct compile dependencies in native host job filters.

`go test ./hack/ci` fails when a Ginkgo label or Go test package has no tier, or
when the manifest names a label that no longer exists. New tests need no
workflow edits.

## Release retries

A tag build started by Publish Release asks the default branch to check a failed
attempt. The check waits for the build to finish. It shares the same retry rules
and per-commit limit with the automatic check for completed workflows. If another
attempt has started, the old request cannot retry it.

To see what the check would do without starting any jobs:

```sh
go run ./hack/ci rerun-no-runner --run-id "$RUN_ID" --attempt "$RUN_ATTEMPT" --dry-run
```

## Compare release times

To see how long downloads took to finalize, pass one or more Release workflow run IDs. This reads GitHub Actions metadata with `gh api`. It does not retry jobs or change releases.

```sh
go run ./hack/ci release-timing 52389665876 52411296133
```

`--repo owner/name` defaults to `GITHUB_REPOSITORY` or `devsy-org/devsy`. Compare prereleases with prereleases and stable releases with stable releases. The stable path also publishes Homebrew packages.

| Column | Wall time or count |
| --- | --- |
| Attempts | Workflow attempts, including the first |
| No runner | Mac packaging jobs that failed or were cancelled with no runner or steps. This alone does not establish why. |
| To request | From workflow creation to the first Mac packaging job request |
| Wait/retry | From that request to the start of the successful Mac packaging job. Includes time between attempts and any failed builds. |
| Mac build | Successful Mac packaging job, including signing |
| After Mac | From the end of that job to the end of the first successful Finalize Release job |
| Total | From workflow creation to successful finalization. Excludes later verification and SDK publishing. |

A dash means a milestone is missing or its timestamps are inconsistent. A failed or running workflow can still have a total if it already finalized the downloads. The report recognizes `Build Desktop App (macos)` and `Finalize Release` by name. Update those names in the report if the workflow changes.

## Commands

| Command | Purpose |
| --- | --- |
| `ci matrix [--group G] [--secret-available] [--mode full\|pr] [--changed-files FILE]` | Print unit, build, and E2E job matrices as GitHub outputs. Apply change selection and secret availability. |
| `ci unit [--os GOOS] [--step NAME] [--shard I/N] [--list] [--coverprofile P]` | Run the unit tier on this machine. |
| `ci e2e prepare --bin-src DIR --e2e-dir DIR` | Put the CLI binaries next to `e2e.test`. |
| `ci e2e run --label L --runner R` | Run a suite, with its focused checks, sudo and environment setup, and post checks. |
| `ci setup host --label L --runner R` | Run the suite's `host_setup` actions: `remove-docker` and `insecure-registry`. |
| `ci setup podman-linux ...` | Download, verify, and install the pinned static Podman build. |
| `ci release-timing [--repo OWNER/REPO] ID...` | Compare release times across attempts, including the wait for Mac packaging. |
| `ci cancel-stale --sha SHA` | Cancel the unfinished pull request runs of a commit whose pull request closed. |
| `ci success --always-run JOBS` | Fold the `needs` results into the required `CI Success` check. |
| `ci rerun-no-runner --run-id ID [--attempt N] [--ignore JOBS] [--dry-run]` | Retry failed jobs only when every failure matches a known runner problem. Missing macOS runners have a budget of five retries per workflow and commit. A Windows Go runtime crash on an AMX host qualifies only on the first attempt. |
| `ci lint-report [--report FILE] [--summary FILE]` | Run golangci-lint over the whole tree without only-new-issues, write the full JSON report, and append per-linter and per-file counts to the job summary. Findings do not fail it. A run that does not finish (config or build error, timeout, missing binary) does. Used by `.github/workflows/lint-report.yml`, which runs weekly and on manual dispatch. |
| `ci cache-prune [--week YYYY-Www] [--dry-run]` | Delete the caches of closed pull requests, and main's `go-unit` caches from earlier weeks once a compatible cache exists for the current week: same OS, architecture, Go version and GitHub cache version. |

The Podman and MicroSandbox runtime helpers live in `hack/podman_ci` and
`hack/microsandbox`.
