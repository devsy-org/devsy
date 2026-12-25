# devsy repos: one change across many repositories

A person or a coding agent gives Devsy a list of repositories and a script.
Each repository gets its own workspace from its own `devcontainer.json`, runs
the change and its tests, and ends with a diff. Nothing leaves the machine until
the diffs have been shown and confirmed.

## Commands

| Command | What it does |
| --- | --- |
| `devsy repos run NAME` | Start a batch, or resume it |
| `devsy repos status [NAME]` | Summary of all batches or one batch |
| `devsy repos diff NAME` | The diff of each repository |
| `devsy repos publish NAME` | Show the diffs, ask, push branches, open pull requests |
| `devsy repos follow NAME` | Show pull request state, and merge after asking |
| `devsy repos delete NAME` | Remove leftover workspaces and the batch directory |

## Per repository

1. The host makes a bare clone, `repo.git`, which is never shared with a
   container, and a `checkout` copy of it.
2. `devsy workspace up checkout` builds the workspace from the repository's own
   devcontainer configuration.
3. Inside the workspace a tree is recorded before the change, the change script
   runs, and the patch is the difference between the two trees. Files written by
   setup hooks or by the tests are not part of it.
4. The test command runs.
5. The workspace and the checkout are removed.
6. The host applies the patch to the base commit in `repo.git`. The diff shown
   later is produced by host Git from that tree, and publishing commits the same
   tree.

The runner drives the `devsy` program itself as a child process, so each
workspace has its own process, log and signals.

## Limits

* `--parallel` sets how many repositories run at once: 2 by default, 16 at most.
* `--timeout` bounds each repository: 1 hour by default.
* A change script may be up to 1 MiB and a patch up to 20 MiB.

## Resuming

State is written after every step to
`<context>/batches/NAME/batch.json`. Running `devsy repos run NAME` again reruns
only the repositories that failed, failed their tests or never finished, with
the script and options saved by the first run. Publishing again skips pull
requests that already exist. A lock file keeps two processes off one batch.

## Cleanup

Workspaces are deleted after each repository, also after a failure or an
interrupt, unless `--keep-failed` is given. Workspace names are derived from the
batch and repository, so a resumed run first deletes what a killed run left.

## Trust

A batch runs unattended over many repositories, so each is untrusted by
default, as in `devsy reproduce`: a devcontainer configuration that asks for access
to the host is refused (`initializeCommand`, Compose, `runArgs`, extra
privileges or mounts, host environment variables), and the workspace gets none
of this machine's Git, GitHub, Docker, SSH or GPG credentials, nor dotfiles.
`--trust-repositories` lifts both for the whole batch. This is not a sandbox for
hostile code.

* A patch comes from a container, so it is treated as untrusted: Git applies it
  to an index only, and control characters are removed before it is printed.
* The host never runs Git in `checkout` after a container has seen it.
* Pushing and merging ask first. Without a terminal they refuse unless `--yes`
  is given. Merging is limited to the commit that Devsy pushed.

## Not included

Submodules, Git LFS content, and opening pull requests on hosts other than
GitHub. For those hosts the branch is pushed and the pull request is left to you.
