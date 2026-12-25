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

Seventeen tests cover the rest: a second process on the same plan, results tested together and split, killed between any two steps, killed with `kill -9` while an agent is working, killed between moving the branch and saving, the plan edited midway, a broken plan edit, a stuck agent, a task that never succeeds, a change outside its paths, checks that turn unstable, and a task that asks a question. A randomized test runs 18 tasks that all insert at the same spot of three shared files, with random dependencies, agents that fail and up to eight random kills per run; in more than 20 runs, with one to five results tested together, it always ended complete, with each task in the result exactly once, after 6 to 14 conflicts.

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

Could the runner serve it? Half of it. The scheduling half (what may start, retries, reassignment, the plan file) would be unused, because Orca's Run and Tasks already do that. The adding half is what Orca lacks, and in the code it is already separate (`integrate.go`: stack, check, split, publish, with the state and the lock). Exposed as its own command, something like `devsy land`, it would serve Orca, Claude Code's teams, a person with three terminals, and this runner alike. That is the smallest piece of this work that is useful to people who already have an orchestrator, and it does not compete with any of them.

## Not built

- Real agents. Every agent so far is a stand-in that makes fixed edits and reacts to the note it is given.
- Safe transfer out of a workspace. With `--devsy` the host runs git in a checkout a container has written to; `compare` and `batch` take a patch instead, and a product must do the same. Workspaces also start with normal host access.
- Blame beyond the newest result. If the earlier change is the wrong one, the later task still has to adapt, and gives up after `maxAttempts`.
- Cost. Nothing counts tokens.

## Verdict

**Does a team beat one agent working longer?** On time, sometimes; on cost and on correctness, no. The gain is bounded by how wide the plan is, and every collision gives some of it back. Outside evidence points the same way: CooperBench (arXiv 2601.13295) measured two cooperating agents at about 25% success against roughly twice that for one agent doing both tasks, and the vendors' own documentation says teams use significantly more tokens and suit independent work. What made the difference here was not the parallelism. It was the plan, the tested team branch and the saved state, and those help just as much at one task at a time, where the measured conflicts were zero. So the thing worth having is a plan runner in which the number of agents is a setting, starting at one.

**What should Devsy own?** The environment, the team branch, the checks, the state and the record. Not the planning and not the agents' thinking.

**The strongest reason not to build it.** The hard part is splitting the goal, and that belongs to the model vendors, who are all building teams into their own tools and will keep improving them. Devsy's part is about a thousand lines that any of them can write, nobody has asked for it, and the one production user we know of already runs an orchestrator on top of Devsy and uses Devsy as the place where work runs. Being the best place for a task to run and be checked is the stronger position than being one more orchestrator.

**After comparing with Orca.** The verdict stands and gets sharper. Orca already does planning, dispatch and messaging, with a model as coordinator, and does it for any agent. What neither it nor the agent tools' own teams have is the always-passing branch: a mechanical answer to "does this result join, and if not, why". If one thing from this prototype becomes a Devsy feature, it should be that call, not the scheduler.

**Recommendation.** Do not make this the headline of 1.34. Finish the goal loop and `devsy agent` first, because a team is worthless without a trustworthy single task. Then run this prototype once with real agents on a real repository at one and at four agents; if four is not clearly faster for an acceptable cost, keep only the plan runner at one task at a time.
