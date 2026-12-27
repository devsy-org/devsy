# devsy agent run: one goal in, one delivered change out, with the proof attached

Experimental. The loop is in `internal/goal`, with the command in `cmd/goal` (19 tests, run on a sample website with a stand-in agent, a local deploy target and, on Docker, real Devsy workspaces through `devsy agent`). It is an option of an agent task, not a separate idea: `devsy agent start` leaves an agent working, `devsy agent run` waits and judges the result. A 20-goal trial with Claude Code on three real open-source sites (2026-12-25) delivered 10, all marked right by a person, and stopped the other 10. Nothing here has run with a real hosting account.

## The idea

Someone gives a goal in words. Devsy has it planned, built in a workspace, tested, deployed as a running version, checked in that running version, and delivered. No person looks at the steps in between.

What makes that safe is not a better agent. It is one rule: **nothing the writing agent says counts as evidence.** Its "done, and I checked everything" is stored as a claim and never read again. Every step forward needs a check made by something else: the host, the project's own contract as it was before the change, a planner or a reviewer that is a different agent. The result is a record that lists, for each thing that had to be true, who checked it and the files that prove it.

Devsy is the right place for this because independent checking needs a clean copy that the writer never touched, and making clean, repeatable copies of a project is what Devsy does.

## Source and delivery

In Devsy 1.36.0 and later, `--source` accepts a local Git folder, a Git address,
or an existing Devsy workspace. For an address or workspace, Devsy keeps one
bare repository per origin under the goal state directory. The checking loop
still uses local copies of the selected commit.

1. A Git address fetches the selected branch on every run. `--base` takes
   precedence over `@branch`; otherwise Devsy uses the remote default branch.
   A pinned commit or pull request can deliver a branch. `@subpath:` limits the
   writer's changes while the contract and checks still run at the repository root.
2. A workspace sends a Git bundle of its checked-out commit, even when it is
   on another machine. Uncommitted files are not included. A workspace source
   only supports branch delivery.
3. Branch delivery saves `goal/<name>` in Devsy's repository and never pushes
   it. The record gives the repository and a `devsy branch merge` command.
   A clone of the same origin in the current folder also gets the branch if
   the name is free. `agent keep --branch` uses Devsy's repository for the
   origin when the current folder lacks the task's start commit.
4. Merge delivery to a Git address always waits for `--answer release` on
   the current command line. The push names the checked base commit in its
   lease. Rollback uses a lease on the released commit. If the push outcome
   is uncertain, rollback fails, or a release is interrupted, Devsy asks a
   person to check the remote branch and live site.

Git credentials from an address are only used for the Git connection. Devsy
does not store them in the repository or its evidence. Source workspace
lookup uses `--context` and `--provider`. Use `--workspace-context` and
`--workspace-provider` for the generated workspaces. For a Git address or
workspace source, generated workspaces refuse host access. Deploy and live
check commands from the repository require `devsy trust add` for the source.

## The loop

```
goal ─► contract ─► baseline ─► plan ─► [ write ─► capture ─► test ─► deploy ─► check live ─► pictures ─► review ] ─► deliver ─► check live again
          (base)    (before)   (other     └────────────── up to N attempts, each told why the last failed ───────┘     (roll back on failure)
                               agent)
```

1. **Contract.** `.devsy/delivery.json` is read from the base commit, never from the change: how to build, where the output is, how to test, guard checks that must always hold, the pages to photograph, files the change may not touch, and optionally the project's own deploy commands.
2. **Baseline.** The base is built, deployed and checked first. Its tests and guards must pass, its links must resolve, and every page is photographed twice at two sizes to measure how much it changes by itself.
3. **Plan.** The task brings goal checks, or a planner (an agent that is not the writer) turns the goal into goal checks and a list of pages that should look different.
4. **Write.** The agent works in its own Devsy workspace, started and watched through `devsy agent`. Only a patch leaves that workspace.
5. **Capture.** The host applies the patch to a clean copy of the base and makes the commit itself.
6. **Test, build.** In a second clean workspace the agent never saw.
7. **Deploy.** The built output goes to the deploy target as a preview with its own address.
8. **Check live.** Guards and goal checks run against that address, and every link is followed.
9. **Pictures.** Each page is photographed again and compared with before.
10. **Review** (optional). A second agent reads the patch and the evidence and approves or rejects.
11. **Deliver.** As a branch, or by moving the base and making the preview live. After going live the checks run again on the live address, and a failure puts back both the site and the base.

## What must be true before the loop may move on

| Before | This must be true | Checked by | If not |
| --- | --- | --- | --- |
| starting | the contract exists at the base commit | host | ask |
| starting | planner and reviewer are not the writer | host | ask |
| writing | the base builds, passes its tests and guards, has no broken links | host | ask: a failure could not be blamed on the change |
| writing | each page looks the same twice in a row | host | ask: pictures of that page prove nothing |
| writing | there is at least one goal check or one page that should change | host | ask: nothing could show the goal was met |
| writing | **every goal check fails on the base** | host | ask: a check that passes before the change proves nothing |
| capturing | the agent finished and changed something | host | next attempt |
| capturing | the change does not touch the contract, the tests it names, or other protected files | contract at base | ask, always |
| capturing | the change touches no file listed under `askBefore`, and is within `maxChangedLines` | contract at base | ask |
| capturing | the change stays inside the task's allowed paths | host | next attempt |
| deploying | tests pass and it builds in a clean copy | host, clean workspace | next attempt |
| checking | the preview answers | host | next attempt |
| delivering | guards and goal checks pass on the preview, links resolve | host | next attempt |
| delivering | pages the goal names look different; every other page looks the same and reads the same, at desktop and phone width, first screen and whole page | host | next attempt |
| delivering | the reviewer approves | second agent | next attempt |
| going live | the base has not moved since the checks ran | host (compare-and-swap on the ref) | reject; run again on the new base |
| finishing | guards, goal checks and links pass on the live address | host | roll back site and base, reject |

A record may say `delivered` only if every gate of the delivering attempt passed and none of them names the writer as its checker. `devsy agent verify` re-reads a record and its files (each has a SHA-256 in the record) and says whether they still match, so a caller does not have to trust the exit code.

The two rules that do most of the work:

- **Red before, green after.** A goal check has to fail on the base and pass on the change. That rejects checks that test nothing, goals that are already done, and plans whose only checks are "it builds and the tests pass". It caught exactly that in the team coordinator's first plan.
- **Only what the goal names may look different.** The broken change in the demo adds the right price, passes the tests, passes the live checks and breaks the menu on every page. The pictures of the two pages the goal did not mention caught it. The opposite also holds: a change that satisfies the text check with a hidden comment is rejected because the page it should change looks identical.

## Who checks

| Role | Who | Sees | May not |
| --- | --- | --- | --- |
| Writer | the coding agent | its workspace, the goal, why the last attempt failed | count as evidence; touch the contract |
| Planner | a different agent | the goal and the running base | be the writer |
| Host | Devsy, no model | everything | be skipped |
| Reviewer | a different agent | the patch and the evidence folder | be the writer |
| Person | Samuel or a customer | the report page | be needed, unless the loop asks |

Most gates are plain programs. That is on purpose: a model checking a model shares its blind spots, so models are used where judgement is needed (is this the right check for this goal; does this patch do what was asked) and never as the only gate.

## When a check fails

- The attempt is thrown away. Its preview is removed. Nothing reaches the base or the live site.
- The next attempt starts from the base again, not from the failed one, and the agent is told in words which checks failed (`DEVSY_FEEDBACK`).
- After the last attempt the outcome is `rejected` with the failing checks as the reason. The evidence of every attempt is kept.
- A failure after going live rolls back the site and the base ref. If the rollback itself fails, the loop asks a person.

## When it stops and asks

Built: no contract; the base is already broken; a page is not steady enough to photograph; no check could prove the goal; a goal check already passes; the change edits the files it is judged by; the agent asks a question; planner or reviewer is the writer; a live check on a project with nothing to deploy; a rollback that failed; a run that was stopped while releasing; a change to a file the contract lists under `askBefore` (the person answers "approve <file>", and every other check still applies); a change longer than the contract's `maxChangedLines`.

Built for v1.36.0: a time limit and a cost limit across attempts (`maxMinutes`, `maxCostUsd`, read from the agents' own reported cost and checked between agent runs), and a stop before the release: with merge delivery on a project with its own deploy commands, the run saves the checked branch, asks, and `--answer release` releases that exact commit without running the agent again.

Built for v1.36.0: `--key` and `--allow-host` put a workspace limit on the writer and planner workspaces after they start and before the agent does. Check workspaces are not limited.

Not built: catching steps that cannot be undone inside the project's own build, test and check commands (database changes, deleting data, sending messages), limiting cloud resources, and a cost limit for agents that report no cost. File-based cases (migrations, sign-in code, dependency files) are covered by `askBefore` today.

The outcome is one of three, with exit codes 0, 2 and 3: `delivered`, `rejected` (nothing delivered), `needs_person` (a question, and the answer comes back on the next run).

## Deploy target

A target does four things: put a build somewhere with its own address, make one live, put the previous one back, remove one. The prototype has two: a local folder with releases and a `live` link, and "project commands" (`preview`, `promote`, `rollback`, `remove` in the contract, each a shell command that prints the address). The second is how a real account plugs in: Cloudflare Pages, a bucket behind a CDN, a container on a VPS. Both were run in tests.

## One task, and the team above it

"Coordinate a team of agents" splits a large goal into tasks and calls this loop once per task: `devsy agent run --file task.json --result-format json` (it used the earlier `hack/goalloop` program, same task file and record), one JSON record back. In branch mode the loop never touches the base; the change is left as `goal/<id>`. The team thread has already run its six-task plan through this loop. Its record proves a task alone; the team reruns the checks after combining tasks.

## What the prototype is not

- The agent is a script. No real agent has been through it.
- The planner and reviewer are scripts, so nothing here shows how good a model's checks are.
- Checks that run against an address run on the host. For Git address and workspace sources, Devsy refuses these checks from the contract or a generated plan unless the source is explicitly trusted.
- An interrupted run starts over from the beginning. A run killed while it was releasing is noticed by the next run, which asks a person instead of releasing again; it does not repair anything itself.
- Pictures are compared within each page's own measured noise (two pictures of the unchanged page, at most 2%; a change may differ by twice that). That works for static pages and fails for anything with dates, animation or A/B tests; the loop notices and asks instead of guessing.
- Sign-in walls, forms and multi-step flows are not covered. Those need scripted browser checks, which fit as another kind of check.
