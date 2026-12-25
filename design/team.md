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
- A finished task hands back one commit. Results join the team branch **one at a time**, in the order they finish.
- Before a result joins, the whole-project checks run on "team branch plus this result" in a clean checkout, on the host, not by an agent. Only then does the branch move.
- So when something breaks, there is exactly one suspect: the result being added.

This is a merge queue, the same thing that keeps a busy human repository green, applied to agents. It needs no locks, no agent-to-agent chat and no integrator agent. Cursor's write-up of running hundreds of agents reports that locks and an integrator role both made things worse, and that workers resolving their own conflicts worked; this design agrees with that.

## The plan

```json
{
  "name": "shop",
  "source": "project",
  "parallel": 4, "maxAttempts": 3, "timeout": "10m",
  "checks": [{"name": "test", "run": "go test ./..."}],
  "agents": {"alpha": "<command>", "beta": "<command>"},
  "tasks": [
    {"id": "price", "goal": "...", "checks": [...], "agents": ["alpha"]},
    {"id": "csv", "goal": "...", "needs": ["price"]},
    {"id": "docs", "goal": "...", "needs": ["csv", "json"], "paths": ["docs/**"], "agents": ["alpha", "beta"]}
  ]
}
```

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

Fourteen tests cover the rest: killed between any two steps, killed with `kill -9` while an agent is working, killed between moving the branch and saving, the plan edited midway, a broken plan edit, a stuck agent, a task that never succeeds, a change outside its paths, checks that turn unstable, and a task that asks a question. A randomized test runs 18 tasks that all insert at the same spot of three shared files, with random dependencies, agents that fail and up to eight random kills per run; in 13 runs it always ended complete, with each task in the result exactly once, after 6 to 14 conflicts.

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

## Not built

- Real agents. Every agent so far is a stand-in that makes fixed edits and reacts to the note it is given.
- Safe transfer out of a workspace. With `--devsy` the host runs git in a checkout a container has written to; `compare` and `batch` take a patch instead, and a product must do the same. Workspaces also start with normal host access.
- Batching. Results are added one at a time, so the whole-project checks run once per task. With a 20-minute suite that is the bottleneck; the fix is to test several results together and split the batch when it fails.
- Blame beyond the newest result. If the earlier change is the wrong one, the later task still has to adapt, and gives up after `maxAttempts`.
- A lock against two processes on one plan (`compare` and `batch` have one to reuse).
- Cost. Nothing counts tokens.

## Verdict

**Does a team beat one agent working longer?** On time, sometimes; on cost and on correctness, no. The gain is bounded by how wide the plan is, and every collision gives some of it back. Outside evidence points the same way: CooperBench (arXiv 2601.13295) measured two cooperating agents at about 25% success against roughly twice that for one agent doing both tasks, and the vendors' own documentation says teams use significantly more tokens and suit independent work. What made the difference here was not the parallelism. It was the plan, the tested team branch and the saved state, and those help just as much at one task at a time, where the measured conflicts were zero. So the thing worth having is a plan runner in which the number of agents is a setting, starting at one.

**What should Devsy own?** The environment, the team branch, the checks, the state and the record. Not the planning and not the agents' thinking.

**The strongest reason not to build it.** The hard part is splitting the goal, and that belongs to the model vendors, who are all building teams into their own tools and will keep improving them. Devsy's part is about a thousand lines that any of them can write, nobody has asked for it, and the one production user we know of already runs an orchestrator on top of Devsy and uses Devsy as the place where work runs. Being the best place for a task to run and be checked is the stronger position than being one more orchestrator.

**Recommendation.** Do not make this the headline of 1.34. Finish the goal loop and `devsy agent` first, because a team is worthless without a trustworthy single task. Then run this prototype once with real agents on a real repository at one and at four agents; if four is not clearly faster for an acceptable cost, keep only the plan runner at one task at a time.
