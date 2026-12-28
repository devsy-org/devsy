# devsy agent: an agent that keeps working while you are away

Experimental. Ships after v1.33.0. Tested on Docker with a stand-in agent.

## The idea

The work belongs to the workspace, not to the terminal or app that started it. Devsy's helper inside the workspace supervises the agent and keeps everything about the task in files there. The CLI, and later the app, only read that state through short `workspace exec` calls. There is no daemon on the user's machine, no database and no central service.

```
devsy agent start|status|logs|answer|...        (host; each call is one short `workspace exec`)
      |
devsy internal agent-task start|poll|...        (helper in the workspace; answers one JSON line)
      |  starts, then exits
devsy internal agent-task supervise NAME        (own session, outlives every connection)
      |  holds the workspace's activity so the idle timer does not stop it
sh -c "<agent command>"                          (own process group, output to output.log)
```

## Commands

| Command | What it does |
| --- | --- |
| `devsy agent start WS --task "..." --agent A` | Start and return. `--follow` stays and shows output |
| `devsy agent status [WS] [TASK]` | Tasks in one workspace, or in every running one |
| `devsy agent logs WS [TASK] [-f]` | Output so far; `-f` follows through lost connections |
| `devsy agent wait WS [TASK]` | Block until it stops; exit 0 only when it finished |
| `devsy agent answer WS "text"` | Answer a question, or give a finished agent a follow-up |
| `devsy agent resume WS` | Run a stopped, interrupted, failed or signed-out task again |
| `devsy agent stop WS [TASK]` | End the agent's whole process group; edits stay |
| `devsy agent diff WS [TASK] [--stat]` | What changed in the folder since the task started |
| `devsy agent keep WS [TASK] [--branch B] [--source REPO]` | Mark the result kept and record it as a commit; with `--branch`, also as a new branch, in the workspace and in the local repository |
| `devsy agent discard WS [TASK]` | Put the folder back as it was at the start |

Agents are compare's: `--agent claude` and the other built-in names, or `name=command`, with the same `--pass-env`, `--waiting-exit` and `--login-exit`. The task defaults to the latest one in the workspace.

## State in the workspace

One directory per task, `<git dir>/devsy-agent-tasks/<name>/`, or `~/.devsy/agent-tasks/` when the folder is not a git repository:

- `state.json`: task, command, state, turn, question, exit code, times, starting commit and tree, change counts, and the supervisor's process id with its start time. Written atomically, only by the supervisor while it runs.
- `output.log`: the agent's output, appended across turns. Values passed with `--pass-env` are masked line by line.
- `supervisor.log`: the supervisor's own notes.

It lives in the git directory because that is in the workspace's persistent storage, is never committed and is never part of a diff. For a local folder workspace the git directory is the user's own folder, so tasks survive deleting and recreating the workspace, and a new workspace on the same folder sees them.

`--pass-env` values travel on the standard input of `workspace exec`, are handed to the supervisor as environment, and are never written to disk. `answer` and `resume` take `--pass-env` again for the same reason.

## States

| State | Means |
| --- | --- |
| `running` | The supervisor is alive |
| `done` | The agent exited 0 |
| `waiting` | A built-in agent's final message ends with a `<devsy-question>` block, or a command exited with its "needs input" code and the last output line is the question |
| `no_login` | Exited with its "not signed in" code or message |
| `failed` | Any other exit, or the time limit |
| `stopped` | `devsy agent stop` |
| `interrupted` | The state says running but the supervisor is gone: the workspace stopped or restarted, or the supervisor was killed. Derived when read, never stored |

`answer` and `resume` are one operation: run the command again in the same folder with the turn number raised, the answer in `DEVSY_ANSWER` and on standard input. A built-in agent is given its own resume command instead: the session ID is read from its JSON output, and the reply is the new prompt. If the home folder that held the session is gone, the first command runs again with the task and the reply. A waiting task holds no process, so it survives a restart. Nothing resumes by itself after a restart; the person decides.

## What it survives (measured on Docker, 2026-12-25)

- Closed terminal: `start` returns in about half a second and nothing of it remains on the host.
- Killed client: `kill -9` on a following client; the task finished.
- Lost connection while following: the transport was killed mid-wait; the client said so, retried with backoff, continued at the same byte and printed nothing twice.
- Workspace stopped mid-task: status says the workspace is not running. After `workspace up` the task reads `interrupted`, its partial edits are in the folder, and `resume` finished it.
- Older helper: a clear message to update the workspace; everything else in that workspace keeps working.
- Another machine (SSH provider against a local SSH server): after `start` returned there was no client process and no SSH session left; 30 seconds later the task was done with its change in place.
- Idle timer in the container: with `INACTIVITY_TIMEOUT=20s` on Docker, the timer's daemon was still there 35 seconds into a 50 second task and ended within 25 seconds after the task finished.
- Expiry: `devsy workspace prune --expired` skipped an expired workspace set to delete while its agent worked ("agent task ... is working") and deleted it on the next run after the agent finished. The MCP server's check uses the same code.

## Review, keep, discard

The agent works in the workspace's own folder, so the result is already there. `keep` marks the task as kept and records the folder as one commit on the starting commit, under `refs/devsy/agent-tasks/<name>/kept`; `--branch` also makes a branch from it. It never checks out or commits on the current branch, so the folder and the index stay as they are. For a local folder workspace the branch is in the user's own repository. For any other workspace (remote machine, git URL) the host side of `keep --branch` brings it there: the helper's `agent-task bundle` writes a git bundle of the kept ref to stdout, leaving out what the local repository already has (`--have <starting commit>`), the CLI unbundles it into the local repository (the current folder if it holds the starting commit, or `--source`) and creates the branch with `git update-ref <ref> <commit> ""`, which fails if the branch exists. A branch of that name in the local repository is checked before the workspace is asked, so nothing is made on either side when the name is taken. The bundle is capped at 2 GiB. `keep` with the same branch and an unchanged folder can be repeated, so a lost connection during the transfer is repaired by running it again. The JSON gains `keptCommit` and, when a branch arrived, `deliveredTo`. Before the first turn the supervisor records the commit and a tree of the folder as it is, uncommitted work included, through a temporary index. `diff` compares that tree with the folder now. `discard` first saves the current folder as a commit under `refs/devsy/agent-tasks/<name>/discarded`, then returns the files and the branch to the recorded start. The index is reset to the commit, so what was staged before becomes unstaged; contents are the same. Ignored files are not touched.

One task runs in a folder at a time. Several agents on one task is `devsy agent compare`.

## Decisions

- No session host from the connection recovery work: a task needs no live stream, only files, so polling with a byte offset is enough and works with any transport. Recovery makes `workspace exec` itself sturdier underneath.
- No `internal/task`: that keeps a host process alive for `up --detach`. Here the host keeps nothing.
- Compare's agent definitions are reused on the host and sent with the request, so the small helper does not link compare.
- Polling waits inside the workspace for up to 20 seconds per call, so following costs one `exec` per burst of output, not one per second.

## Limits

- The machine the workspace is on must stay awake.
- Machines that shut themselves down when idle: while the agent runs, the supervisor touches a `heartbeat` file in the task's directory every 10 seconds. The machine's daemon, which decides on the shutdown, reads the task directories under the workspace's content folder and counts a running task with a heartbeat younger than 45 seconds as activity, for at most 12 hours from the start of the turn. Nothing changes in how devsy and providers talk. Measured with a stand-in machine provider (idle timeout 40 s, shutdown command writes a file): no shutdown during a 90 second task, shutdown 64 seconds after it ended. A machine whose helper is older ignores the heartbeat and shuts down on its timeout; `agent start` prints a note on such providers. A folder that is not a git repository keeps its tasks in the container's home, which the machine cannot see, so it is not held.
- If the supervisor alone is killed, the agent can keep running unsupervised until the container stops. Status says `interrupted`.
- Status across all workspaces runs `exec` in each. Docker refuses a stopped one without starting it; machine providers were not checked.
- Real agents were not run: none can sign in on the build machine.
