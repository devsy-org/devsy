# A team of agents on one project

Experimental prototype (`hack/teamplan`). Not a product command, no pull request. Tested with stand-in agents on a sample project.

## What it is

`compare` gives one task to several agents and a person keeps the best. This is the opposite shape: one larger goal is split into tasks that depend on each other, each task goes to one agent, and the results are added together and tested as a whole.

```
plan.json      tasks, what each needs, who may do it, the whole-project checks
   |
teamplan       decides what may start, adds finished results one at a time,
   |           tests the whole after each, retries, survives a restart
   |
goal loop      one task from goal to checked result ("Turn a goal into delivered change")
   |
devsy agent    one agent that keeps working in one workspace ("Let agents work in the background")
   |
workspace      the project's own devcontainer, one per task
```

Each layer only uses the one below it. The team layer never looks inside a task and never talks to an agent.

## The one idea

There is one **team branch**, and it always passes the whole-project checks. Everything else follows from that.

- A task starts from the tip of the team branch at the moment it starts, never from another task's unfinished work.
- A finished task hands back one commit. Results join the team branch in the order they finish, one at a time unless the plan allows several to be tested together (see "Slow checks").
- Before a result joins, the whole-project checks run on "team branch plus this result" in a clean checkout, on the host, not by an agent. Only then does the branch move.
- So when something breaks, there is exactly one suspect: the result being added.

This is a merge queue, the same thing that keeps a busy human repository green, applied to agents. It needs no locks, no agent-to-agent chat and no integrator agent. Cursor's write-up of running hundreds of agents reports that locks and an integrator role both made things worse, and that workers resolving their own conflicts worked; this design agrees with that.

## The plan

```json
{
  "name": "shop",
  "source": "project",
  "parallel": 1, "batch": 1, "maxAttempts": 3, "timeout": "10m",
  "checks": [{"name": "test", "run": "go test ./..."}],
  "agents": {"alpha": "<command>", "beta": "<command>"},
  "tasks": [
    {"id": "price", "goal": "...", "checks": [...], "agents": ["alpha"]},
    {"id": "csv", "goal": "...", "needs": ["price"]},
    {"id": "docs", "goal": "...", "needs": ["csv", "json"], "paths": ["docs/**"], "agents": ["alpha", "beta"]}
  ]
}
```

`parallel` is how many tasks run at once and defaults to one. One task at a time is the normal way to run a plan; more is a setting for plans that are wide and whose owner would rather spend tokens than wait.

Devsy does not write the plan. Splitting a goal well is the model's job and the main thing that decides whether a team helps; a person or an agent writes `plan.json` and Devsy checks it (unknown needs, cycles, unknown agents) and runs it. A task should be something that can be checked on its own.

## The hard questions

**How is work split so agents don't collide?** Three layers, cheapest first.

1. Dependencies. A task waits until everything it needs is in the team branch, then starts from that tip, so it sees the real code its predecessors wrote, including names they changed under pressure.
2. Declared paths. A task may list the paths it will touch. Two tasks whose paths overlap never run at the same time, and a change outside a task's paths is rejected by the host before it can join.
3. Everything undeclared runs optimistically and is caught when it is added. That is the honest answer: collisions cannot all be predicted, so the design makes them cheap to detect and cheap to redo instead.

**What happens when two results conflict?** The second one to arrive does not apply to the new tip. Devsy does not try to merge it and no agent is asked to "resolve a conflict". The task runs again from the new tip, with a note saying which files collided, which task got there first and what that task was for. Redoing a small task on the new base is more reliable than untangling conflict markers, and it reuses the path every task already takes.

A task that was sent back gets the next turn: nothing else joins the team branch until its redo comes back, so the base it works on cannot move and it cannot be sent back for the same reason twice. Other agents keep working meanwhile; their results wait in line. Without this rule a busy file starves the slowest task, which loses the race again and again until it runs out of attempts.

**What if results pass alone but fail together?** The whole-project checks fail on "team branch plus this result". First the checks are run again on the team branch alone: if they fail there too, the checks or the environment are unstable, no task is blamed, and after three such failures the plan stops and says so. Otherwise the result being added is the one that must adapt: it runs again from the new tip with the failing output and a short description of each change that landed since it started. A study of exactly this failure (STALE, arXiv 2609.25396) found that a description of about 130 tokens of the other change removed 98% of the breakage in its synthetic cases, which is why the note is part of the design and not a nicety.

**How is a failed or stuck task retried or reassigned?** A task that fails its own checks, changes nothing, goes outside its paths, exits badly or runs past the time limit is rejected with the reason. The next attempt goes to the next agent in the task's list, with the reason attached. After `maxAttempts` the task is blocked. Only the tasks that need it are held; everything else carries on, and the plan ends as a partial result that still passes its checks. A person unblocks a task by editing it in the plan (a new goal, another agent) or by answering its question.

**How does the plan change midway?** The plan file is read again on every pass, so editing the file is the whole interface. New tasks are added. A task removed before it joined is stopped and dropped. An edited task that has not joined starts over. A task that has already joined cannot be changed or removed, because other work was built on it: the edit is refused with the advice to add a task that changes it. An edit that breaks the plan (a cycle, an unknown need) is refused and the running plan continues.

**How does it survive a restart?** The team branch is a git ref, so "what is in the result" is never in doubt. Everything else is `team.json`, rewritten atomically after every step. On start:

- Tasks already in the team branch are never run again.
- A finished result that had not been added yet is added now; its commit is in the plan's own repository.
- A result that was being added when the process died: the state records the commit it was about to publish, so comparing that with the team branch says whether it landed.
- Tasks that were running start again from the current tip. Agents the dead process left behind are killed first, so nothing keeps writing. With `devsy agent` underneath, this becomes "attach to the task that is still running in its workspace" instead of starting over.

**What if two processes run the same plan?** The second is refused. The plan's folder holds a lock, the same kind `compare` and `batch` use, and the operating system releases it when the process dies, so a crash never leaves a plan locked.

## Slow checks

Adding one result at a time means one run of the whole-project checks per task. With a suite that takes 20 minutes, that run is the bottleneck, not the agents. With `"batch": N` up to N waiting results are stacked on the team branch and tested once. If the checks pass, all of them join. If they fail, the stack is cut in half and each half is tested by itself, down to the single result that breaks, which is sent back as before; no other result is blamed. A result that does not apply is sent back before any testing.

Measured with nine independent tasks and a check that takes 0.4 seconds:

| | Check runs, one at a time | Check runs, together |
| --- | --- | --- |
| No result is broken | 10 | 3 |
| One result is broken | 12 | 11 to 13 |

So testing together pays when failures are rare and costs nothing much when they are not. It only matters when several results are waiting at once, which needs more than one agent or checks slower than the agents.

## What the prototype showed

Sample project: a small Go library. Six tasks: `price` first; `csv`, `json`, `discount`, `tax` need it; `docs` needs `csv` and `json`. The stand-in agents make fixed edits and react to the note they are given.

| What was planted | What happened |
| --- | --- |
| `csv` and `json` both edit the same two places in one file | The second is sent back, redoes its change on the new tip, joins |
| `discount` and `tax` each add a function called `Total`, in different files | Both pass alone. The second fails `go vet` when added, gets the error and the description of the other change, renames its function, joins |
| `docs` by agent alpha leaves out a format, so its own check fails | Rejected, reassigned to beta, joins |

One run ends with all six tasks in one branch, the whole-project checks passing, and `keep` bringing that branch into the user's repository without touching their checkout.

The same plan also ran two other ways:

- With `--devsy`, every task and the whole-project checks ran in their own Devsy workspace on Docker, built from the project's `devcontainer.json`: 78 seconds, seven workspaces, all removed at the end.
- With `--runner`, the goal loop from "Turn a goal into delivered change" did every task in place of the built-in runner, with its own evidence for each. It refused the first version of the plan because the tasks' checks already passed before the change, which was correct: every task needs a check that describes its goal.

Seventeen tests of the plan runner cover the rest: a second process on the same plan, results tested together and split, killed between any two steps, killed with `kill -9` while an agent is working, killed between moving the branch and saving, the plan edited midway, a broken plan edit, a stuck agent, a task that never succeeds, a change outside its paths, checks that turn unstable, and a task that asks a question. A randomized test runs 18 tasks that all insert at the same spot of three shared files, with random dependencies, agents that fail and up to eight random kills per run; in more than 20 runs, with one to five results tested together, it always ended complete, with each task in the result exactly once, after 6 to 14 conflicts.

Timing with every stand-in agent taking 5 seconds:

| | Time | Agent runs | Conflicts | Failed only when combined |
| --- | --- | --- | --- | --- |
| One task at a time | 44s | 8 | 0 | 0 |
| Four at a time | 28s | 9 | 1 | 1 |

Running one at a time, the same two collisions still cost a retry each, but as ordinary test failures inside the task. The team was 1.6 times faster for one extra agent run. The plan's shape allows at most 2 times: three steps instead of six.

## What Devsy should own, and what it should leave

Own:

- A separate real environment per task: the project's own devcontainer, its services and ports, not a second checkout in the same folder. Agent tools' own teams share one machine and tell users to "break the work so each teammate owns a different set of files".
- The team branch and the checks that guard it, run by Devsy in a clean environment and never by the agent that wrote the change.
- The saved state, so a plan outlives a terminal, a laptop lid and a crash. Claude Code's agent teams are documented as not resumable.
- Agents from any vendor in one plan, so a task can move from one to another.
- The record of what happened: which attempt, which agent, which check, which evidence.

Leave to the agent tools:

- Writing the plan and deciding how fine the tasks are.
- Sub-agents inside one task, and any conversation between agents.
- Resolving conflicts. Devsy only says what collided and starts the task again.
- Judging whether the result is good beyond the checks it was given.

## Orca's orchestration, and what it would need from Devsy

Orca (https://orca.dev/docs/cli/orchestration, experimental there too) has the half this prototype deliberately leaves to others. A coordinator agent creates a Run and Tasks with dependencies, starts a worker per task with `orca orchestration worker-start --task ... --agent ... --worktree new-child`, and is woken by mail when a worker reports `worker_done`, asks a question or dies. Workers are agents in git worktrees, on this machine or a paired server. Retries reuse the failed worker's worktree. It is a good dispatcher and mailbox, and the planning is done by a model, which is where planning belongs.

What its documentation does not cover is what happens after `worker_done`: there is nothing about merging the workers' branches, about conflicts between them, or about a test that the combined result must pass. Its only gate is a question for the coordinator. A worker also reports finished work with bad results as "succeeded". So the coordinator agent has to merge and judge by itself, in its own context, which is the integrator role that Cursor found to be the bottleneck.

That gap is exactly the bottom half of this prototype. A coordinator like Orca's would need three things from Devsy:

1. **A place for each worker that is more than a worktree**: the project's devcontainer with its services and ports. This exists today (`devsy workspace up`), and one user already runs Orca on Devsy this way.
2. **One call to hand in a result**: "here is the commit for task T, made on base B". Devsy stacks it on the team branch, runs the whole-project checks in a clean workspace, and answers with one record: joined (and the new tip), does not apply (which files, which task got there first), fails combined (which check, the output, what landed meanwhile), or checks unstable. The coordinator forwards the note to the worker with `orca orchestration send --to dispatch:<id>` or retries with `--retry-of`.
3. **The tip to start the next worker from**, so new work begins on what has already joined.

Could the runner serve it? Half of it. The scheduling half (what may start, retries, reassignment, the plan file) would be unused, because Orca's Run and Tasks already do that. The adding half is what Orca lacks. It is now built as its own call, described next.

## Handing in a result

One call, no plan file, usable from any coordinator's workers:

```
teamplan land --onto team/shop [--result HEAD] [--task tax] [--goal "..."] [--from main] [--devsy /path/to/devsy] [--json]
```

It is run in the repository or in any working folder of it, which is where an Orca worker already is. The matching MCP tool is `land_result` (`teamplan mcp`), with the same answer.

What it does, under a lock so that only one result is added at a time:

1. Reads the checks from `.devsy/delivery.json` **as it is on the shared branch**, not as the result has it, so a result cannot loosen the checks it is judged by. A result that changes `.devsy/` is refused. (`--check name=command` overrides, for projects without the file.) This is the same file the goal loop uses.
2. Merges the result onto the tip of the shared branch in a clean checkout of its own. Nobody's working folder is touched.
3. Copies the merged files, without any git data, into a second folder and runs the checks there: on the host, or with `--devsy` in a workspace built from the project's devcontainer. The host never runs git in a folder a workspace could write to, which is the rule `compare` and `batch` follow, and nothing the checks do can change the commit that is about to be added.
4. If they pass, moves the shared branch to the merge, and only if the branch is still where it was.

The answer is one record:

| outcome | exit | meaning | what the worker does |
| --- | --- | --- | --- |
| `added` | 0 | the shared branch holds it; `tip` is the new commit | start further work from the branch |
| `already_added` | 0 | nothing to do | |
| `conflict` | 2 | `files` collided; `reason` names whose work got there first | merge the branch, keep what was added, hand in again |
| `fails_combined` | 2 | the checks pass on the branch and fail with this result; `check` and `output` say how | merge the branch, make both work, hand in again |
| `checks_unstable` | 3 | the branch fails by itself, or the check failed once and passed when run again on the same code | hand in again; a person looks at the branch or the check |
| `refused` | 3 | no such branch, branch checked out somewhere, no checks, checks changed, or timed out | see `reason` |

For `conflict` and `fails_combined` the record carries `addedSinceYourBase` (each piece of work that joined after this one was started: its task, its goal, the files it changed) and `advice`, a sentence the coordinator can forward to the worker unchanged. That is the short description of the other change that the STALE study found to remove most combined failures.

Design choices worth knowing:

- **No side file holds the history.** Every addition is one merge commit on the shared branch, named after the task, with the goal as its body. "What joined since your base" is read from git, so it is right after a crash and right when someone else moved the branch.
- **A task that was sent back has the next turn.** For ten minutes (`--turn`), other tasks' calls wait for it. Without this, eight workers on one file needed up to four hand-ins each; with it, never more than two. If the worker does not come back, the turn expires.
- **The shared branch must not be checked out anywhere**, because moving it would make that folder look changed. The call refuses instead.
- **One workspace is kept per shared branch.** The first call builds it (about 12 seconds on Docker with the image local); later calls replace the files in it and cost only the checks (1.2 seconds on the sample). Build caches inside it stay warm, so `--fresh-workspace` exists for a call that must start from nothing, and `--remove-workspace` removes the kept one.
- **Killed in the middle, nothing has happened.** The branch moves in one step at the very end.
- **A failing check is run a second time before anyone is blamed.** A check that passes the second time is unreliable, and the answer says so instead of sending the worker to fix code that may be fine. It costs one extra run of one check, and only on a failure.
- **A check has a time limit** (`--timeout`, ten minutes by default). A check that runs past it is stopped with everything it started and counts as failed, so one hung test cannot hold the queue for every other worker. In a workspace the kept workspace is thrown away with it, because the stopped command may still be running inside.
- **If a person pushes to the shared branch while the checks run, the call starts over on the new tip** once, instead of sending the worker away. Nothing is ever added on top of a state it was not checked with.

Shown with a stand-in coordinator and workers in their own git worktrees (`TestCoordinatorWithTwoWorkersWhoseResultsFailTogether`): `discount` and `tax` each add a function called `Total` and hand in at the same moment. One is added. The other gets `fails_combined` with the compiler's message and the description of the first, is told so by the coordinator, redoes its change and is added. The same was run by hand with the checks in real Devsy workspaces (`demo-hand-in.txt`).

- **The check workspace starts with restricted host access**, as `batch` and `compare` do, because it runs code that agents wrote. `--trust-project` turns that off. When a result changes `.devcontainer/`, the kept workspace is rebuilt first, so the result is checked in the container it asks for.

- **Several results can be handed in with one call** (`--batch FILE`, or the MCP tool `land_results`). They are merged in order and the checks run once on all of them. Only when that fails are they split in halves and, at the end, checked one at a time, where each gets the same answers as a single hand-in. Three good results cost one check run instead of three; a result that conflicts is taken out of the group and handed in by itself afterwards. This is for projects with slow checks, and the coordinator decides when to use it.

## Not built

- Real agents. Every agent so far is a stand-in that makes fixed edits and reacts to the note it is given.
- Safe transfer out of a workspace in the plan runner. With `--devsy` its host runs git in a checkout a container has written to, and its workspaces start with normal host access. The hand-in call has neither problem: its checks run on a copy without git data, in a workspace with restricted host access.
- Blame beyond the newest result. If the earlier change is the wrong one, the later task still has to adapt, and gives up after `maxAttempts`.
- Cost. Nothing counts tokens.

## Verdict

**Does a team beat one agent working longer?** On time, sometimes; on cost and on correctness, no. The gain is bounded by how wide the plan is, and every collision gives some of it back. Outside evidence points the same way: CooperBench (arXiv 2601.13295) measured two cooperating agents at about 25% success against roughly twice that for one agent doing both tasks, and the vendors' own documentation says teams use significantly more tokens and suit independent work. What made the difference here was not the parallelism. It was the plan, the tested team branch and the saved state, and those help just as much at one task at a time, where the measured conflicts were zero. So the thing worth having is a plan runner in which the number of agents is a setting, starting at one.

**What should Devsy own?** The environment, the team branch, the checks, the state and the record. Not the planning and not the agents' thinking.

**The strongest reason not to build it.** The hard part is splitting the goal, and that belongs to the model vendors, who are all building teams into their own tools and will keep improving them. Devsy's part is about a thousand lines that any of them can write, nobody has asked for it, and the one production user we know of already runs an orchestrator on top of Devsy and uses Devsy as the place where work runs. Being the best place for a task to run and be checked is the stronger position than being one more orchestrator.

**After comparing with Orca.** The verdict stands and gets sharper. Orca already does planning, dispatch and messaging, with a model as coordinator, and does it for any agent. What neither it nor the agent tools' own teams have is the always-passing branch: a mechanical answer to "does this result join, and if not, why". If one thing from this prototype becomes a Devsy feature, it should be that call, not the scheduler. It is built here as `teamplan land` and holds up under two workers that clash, eight on one file, a kill in the middle and real workspaces, so it is the part I would move into Devsy proper first, as `devsy land` plus an MCP tool.

**Recommendation.** Do not build a Devsy coordinator, and do not make a team the headline of 1.34. Finish the goal loop and `devsy agent` first, because nothing built on a single task is worth more than that task. Then move the hand-in call into Devsy as `devsy land` with its MCP tool, and try it once under Orca with two real workers. Keep the plan runner as an experiment at one task at a time until real agents have run it.
