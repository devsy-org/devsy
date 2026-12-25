# devsy agent compare: several agents, one task, keep the best

Experimental. Local git repository as the source, any provider that `devsy workspace up <folder>` supports (tested on Docker).

## Commands

| Command | What it does |
| --- | --- |
| `devsy agent compare run NAME --task "..." --agent A [--agent B] [--tries N]` | Start, or resume with only the name |
| `devsy agent compare status [NAME]` | Candidates side by side: state, changes, tests, time |
| `devsy agent compare diff NAME CANDIDATE [OTHER]` | One candidate's change, or the difference between two |
| `devsy agent compare answer NAME CANDIDATE "text"` | Continue a candidate that stopped to ask |
| `devsy agent compare keep NAME CANDIDATE [--branch B]` | Bring one result back as a new branch |
| `devsy agent compare stop NAME` | Stop a run from another terminal |
| `devsy agent compare delete NAME` | Remove the copies this run made |

The name is `compare` because that is what the user does with the result. It is a sibling of `batch` (one change, many repositories); this is one repository, many changes. It is a separate command on the same parts, not a batch mode: batch keys everything by repository and ends in pull requests, while here the unit is a candidate and the end is one branch.

## Copies: one snapshot, one clone each

1. The host makes one bare clone of the user's repository per run (`source.git`). It is never mounted into a container. Cloning a local path hardlinks objects, so this costs almost nothing.
2. The base is `HEAD`. With `--include-uncommitted`, the working tree is written into `source.git` as a tree through a temporary index (`--git-dir=source.git --work-tree=<repo>`), so the user's index, branches and object store are not written to. Without the flag, a dirty tree gets a warning that agents start from the last commit.
3. Each candidate gets `git clone --no-hardlinks source.git checkout`. Measured in the brief: 0.5s and 51MB per copy for devsy. Worktrees would be cheaper (0.2s) but break inside containers, and hardlinked objects would be chowned by the container user.
4. The first candidate's workspace starts alone, so the image is built or pulled once. The rest then start in parallel from the provider's cache (11.8s for one, 14s for three in the brief). `--prebuild-repo` passes through to `up` for projects with a slow build.
5. Gitignored files (`.env`, `node_modules`) are not copied. `postCreateCommand` installs dependencies per copy, and `--setup-cmd` runs in each copy before the agent; what it writes is not part of the change.

Rejected: snapshot restore per candidate (needs a registry, fails with more than one mount, leaves broken workspaces on failure); copying the folder (3GB for five copies of a Node project).

## Keeping candidates apart

- Workspace id `cmp-<run>-<candidate>`, so container names, Compose projects, the per-workspace agent volume and logs are separate already.
- Projects that pin a host port, container name or Compose `name:` cannot run twice. Devsy does not rewrite them. The second copy fails at start with its log, and the answer is `--parallel 1`: a finished candidate's workspace is removed before the next starts, because results are saved on the host first.
- Named cache volumes in `mounts` are shared between copies. In the default restricted mode they are refused with the other host mounts; with `--trust-repository` they are shared as the project wrote them.
- Trust: the same rule as batch and repro. Default is restricted host access. `--trust-repository` gives the project the machine, as it would have with `devsy workspace up`.

## How a candidate ends

The agent is a shell command, run inside the copy with stdin closed, with `DEVSY_TASK`, `DEVSY_CANDIDATE` and `DEVSY_TRY` set. `--agent claude` picks a built-in command line; `--agent name=command` is any command.

| State | Means |
| --- | --- |
| `changed` | exited 0 and the files differ from the base |
| `unchanged` | exited 0 with no change. A headless agent that ends its turn with a question looks like this, so status shows its last output line |
| `waiting` | exited with the agent's "needs input" code. The copy is kept; `compare answer` runs the agent again there with the answer on stdin and in `DEVSY_ANSWER` |
| `no_login` | exited with the agent's "not signed in" code. Resuming runs it again in a fresh copy |
| `failed` | any other exit, a timeout, or a start failure. Edits made before the failure are still saved and shown |
| `cancelled` | interrupted. Edits so far are saved |

The built-in agents report a missing sign-in through their real output: Claude Code, Codex, Gemini CLI and Copilot CLI each exit within four seconds with a recognisable message (checked without accounts on 2026-12-25), which is matched on a non-zero exit. Exit codes for waiting and no login are per agent (`--waiting-exit`, `--login-exit` for custom commands), because agents share no convention. `--timeout` bounds each candidate.

Logins: `--pass-env NAME` takes a host variable, never stores the value, masks it in logs, and drops a diff that contains it (batch's rule). One login serves all candidates. A rate limit fails that candidate; running `compare run NAME` again retries only the ones that did not finish.

State is saved after every step in `<context>/comparisons/NAME/compare.json` under a lock. After a crash or a closed terminal, `run NAME` deletes leftover workspaces of unfinished candidates and runs those again. Finished candidates are left alone. Detaching (`--detach`) is not built; it should reuse `internal/task`.

## Comparing

For each candidate the host stores the patch between the tree before the agent ran and the tree after (committed or not, tests excluded), applies it to the base in `source.git`, and keeps the resulting tree. So diffs come from host git, not from files a container wrote. Status shows files, lines added and removed, the test result (`--test-cmd`, run after the change is captured), agent time, and which candidates produced identical trees. `diff NAME A B` compares two candidates directly.

Under the table, status lists for each candidate the files it changed (largest first), which files only that candidate touched, and a "look at" line: tests failed or not run, the agent did not finish, test files removed or rewritten, files deleted, binary files, dependency files, build or CI files, and a change much larger than the smallest one. These are pointers for the reader, not a score; Devsy does not pick a winner.

Cost and tokens are not compared: only some agents report them.

## Bringing the winner back

`keep` makes one commit from the candidate's tree on the base and fetches it into the user's repository as a new branch, `compare/<run>-<candidate>` by default. It refuses if the branch exists. It never checks out, merges, or writes the index or working tree, so uncommitted work is untouched; the user merges when ready. The agent's own commits are squashed into one, because only a patch crosses from the container to the host.

## Cleaning up

Workspaces and checkouts are removed as each candidate finishes, after its change is saved; `--keep-workspaces` keeps them for a look inside. If saving fails, the copy stays and status says so. `delete` removes only workspaces and folders recorded in this run, and asks for `--force` when candidates with changes exist and none was kept.

## Tools for agents

The MCP server has `compare_start` (starts `devsy agent compare run` as a detached process and returns), `compare_status` (state, review and whether it is still running) and `compare_diff`. There is no tool to keep a result: that stays the person's decision, and status tells the agent to suggest the command. `trust_repository` needs the server's `--allow-trust-repository`, as for `reproduce`. Host environment variables cannot be passed through these tools; agent logins come from stored Devsy secrets.
