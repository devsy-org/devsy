# Moving a workspace to another machine

Experimental prototype, 2026-12-25. Code: devsy branch `sk/project-thread-a1h7rn`, `internal/workspacemove` and `hack/movelab`. No pull request, no CI.

## Verdict

**Reliable enough to build: yes, as a narrow experimental command.** In the lab every interrupted move ended in one of two states: a copy on the other machine that was checked byte for byte and started healthy, or the original running again with nothing left behind. That held for a move stopped dead before each step, the command killed with `kill -9` in the middle of a copy, Ctrl-C, a dropped connection, the other machine's Docker dying mid-copy, and a copy that never became healthy. See "What was tested" in handover.md for the list and its limits.

**First version:** `devsy workspace move <workspace> --to <provider or machine>` between Docker-based providers with the same processor type. It stops the workspace, copies it, proves the copy, starts it there, and keeps the original (stopped) until `--finish`. `--undo` brings the original back at any point before that. Details under "First version" below.

**Strongest reason not to build it:** it is stop and copy, so running processes die. An agent in the middle of a long job has to be restarted on the other machine, and even a move that fails and is undone restarts the original workspace. Starting the job on the right machine in the first place already works today and costs nothing. Move earns its place only for work that is already in progress in a workspace: uncommitted files, a filled database, tools installed by hand. The second reason is exposure: a bug here loses people's work, and the cases we cannot test (Docker Desktop on Mac and Windows, rootless Docker, Podman, real networks) are many.

## What a workspace is made of, and what happens to each part

| Part | Where it lives | On a move |
|---|---|---|
| Project files, including uncommitted, untracked and ignored files (`.env`, `node_modules`) | a folder mounted into the container (laptop folder, or `contents/<id>` on a machine) | **copied** as files, checked |
| Named and anonymous volumes (database data, home folders, caches, devsy's agent volume) | Docker volumes | **copied**, checked |
| Tools installed by hand, files changed inside the container | the container's writable layer | **copied** (two ways, below) |
| Container settings: command, environment, user, health check, ports, capabilities, networks and names other services use | the container's configuration | **recreated exactly** from the original's configuration |
| Images | Docker image store | **sent** as they are; identical image ids on both sides |
| Workspace settings in devsy (IDE, options, provider) | devsy's `workspace.json` on the user's computer | stay; only the provider and machine fields change |
| Git credentials, SSH agent, Docker credentials | forwarded live by devsy at connect time | nothing to move |
| Secrets in the container's environment or in files (`.env`, an agent's sign-in in the home folder) | container configuration, volumes | move with it, over the user's own connection. Nothing is written to a registry or to the journal. The other machine's administrators can read them: moving there means trusting it |
| Running processes, open terminals, port forwards, memory | the kernel | **not moved.** Containers start again from their own start command; devsy runs its start hooks again. The move lists what was running so the user knows what to start again |
| Files that are sockets | | not copied (they belong to processes) |
| A single file mounted from the machine, the Docker socket | the machine | not copied; reported |

Different processor types (an Apple laptop to an x86 server): images and anything compiled inside the container cannot run there. The move refuses and says so. The fallback for a later version is "rebuild there, move the data": copy project files and volumes, let `devsy up` build the container for the new processor, and say that hand-installed tools are gone. Not built.

## How a move runs

One journal file on the user's computer records the plan and each finished step. The plan is made while the workspace still runs and changes nothing.

1. **Check first.** Same processor type, none of the names (containers, volumes, networks) exist on the other machine, target folders are empty, enough disk (twice the data). A refusal here never stops the workspace.
2. **Stop the original.** Stopped containers give a consistent database and file state. This is the only thing done to the original; it is never changed or deleted by a move. If its containers or mounts are no longer what the plan saw, the move stops here and starts it again.
3. **Copy images, volumes and folders.** Files travel as one canonical tar stream (GNU tar: sorted, numeric owners, extended attributes, ACLs). The stream's SHA-256 is taken in transit; the other side re-reads what it wrote into the same canonical form and must produce the same hash. That check covers content, owners, modes, times, links, attributes and file capabilities.
4. **Recreate networks and containers** with the same names, labels and settings, plus one label naming the move.
5. **Start and prove.** Every container that ran before must be running, healthy where it has a health check, and still up after a pause; optional commands inside the containers must pass.
6. **Moved.** The original stays, stopped, until `finish`. `undo` removes the copy and starts the original. `finish` refuses if the original was started again in the meantime.

Failure handling:
- A step fails (connection drops, disk fills, check fails): the copy is removed and the original is started again, automatically.
- The command itself dies (power, `kill -9`, closed laptop): the journal says where it was. `resume` continues from the unfinished step (each step first removes its own partial result) or `abort` undoes. The original is stopped but intact in the meantime.
- The other machine is unreachable during the undo: the original is started anyway; `abort` cleans the other machine when it is back.
- Everything created on the other machine carries the move's label, and the pre-check guarantees none of those names existed, so cleanup removes only what the move made.

## Two ways to carry the container's own changes

- **Committed image** (first built): `docker commit` each stopped container and send that image. Simple and complete, but the container on the other side then runs a different image than devsy recorded, and devsy's Compose start refuses it ("image does not match its lifecycle contract"). It also sends every layer every time.
- **Original image plus changed files** (`--keep-images`, recommended): send the original image (same id on both sides; a later version can let the other machine pull it instead), recreate the container from the original's full configuration through the Docker API, then copy only the paths `docker diff` reports and delete what was deleted. devsy's checks see the same image. Known gaps: a changed mode or owner on a directory that already existed in the image is not carried; extended attributes inside the container layer are unverified.

## Fit with devsy (tested by hand)

A workspace created by devsy with the Docker provider was moved to a simulated SSH-provider server (sshd in front of a second Docker daemon that could not see the laptop's folders). The project folder was mapped to where devsy keeps content on a machine, `~/.devsy/contexts/<context>/contents/<id>`. After changing only the provider block in `workspace.json`:

- Single container: `devsy workspace ssh` worked and `devsy workspace up` took 1 second, with no rebuild and the same container. Uncommitted files, a hand-installed file, the home folder and the cache volume were there. Later starts did not overwrite the moved files with stale laptop files.
- Compose (app plus PostgreSQL with a volume): data, tools and connection arrived. `devsy workspace up` accepted the workspace once one devsy label that contains file paths (`devsy.overlay.structure`) was updated for the new location. `devsy workspace stop` still failed, because a second label (`devsy.compose.invocation`) and the generated Compose override file still pointed at laptop paths.

So devsy needs no change to how it talks to providers. The move command has to do three things that `devsy up` already knows how to do for a location: compute devsy's own labels for the target, write the generated Compose file there, and switch the provider in the workspace record (keeping the old record for undo).

## What it does about the known snapshot gaps

`devsy snapshot` needs a registry, supports only local workspaces with exactly one mount, and redacts secrets because the registry is shared. Move needs no registry, handles any number of volumes and folders one by one, and removes a failed copy instead of leaving a broken workspace. The same engine could later write to a file or registry, which would give snapshots the same checks.

## First version

In:
- `devsy workspace move <ws> --to <provider|machine>`, plus `--undo`, `--resume`, `--finish`, and `devsy workspace move --status`. Experimental.
- Docker on both sides (Docker, SSH and the cloud machine providers), same processor type, single-container and Compose workspaces.
- Original-image way of copying; data goes through the user's computer.
- The copy and its check run in devsy's agent on each machine (Go, `archive/tar`), not in a helper image.
- A lock so one workspace has one move at a time; the workspace list shows "moved, original kept on X".

Out, said plainly in the docs:
- Running processes and terminals. No live migration.
- Other processor types (refused), Kubernetes, Podman and rootless Docker (untested), microsandbox and Apple containers.
- Direct machine-to-machine transfer and resuming a half-sent file: a dropped connection starts that volume again.
- Sparse files arrive at full size.
- Downtime equals the copy time. A first pass while the workspace still runs would cut it; later.

## Open design questions

- After a move the laptop folder is stale. Keep it, mark it, or offer to remove it at `--finish`? The prototype keeps it and devsy did not re-upload it.
- `--undo` after the copy has been used throws away what was done there. It should ask.
- How long the stopped original is kept before devsy reminds the user to finish.
- Moving back (server to laptop) is the same operation at the Docker level; on a Mac the files pass through Docker Desktop's file sharing, where owners behave differently. Needs a real Mac.

## Provider connections

A side of a move is either a Docker provider, reached through the local Docker CLI and its `DOCKER_HOST`, or a provider with a command channel (SSH and cloud machine providers). For the second, Docker commands run through the provider's `exec.command`, and the Docker API runs over `docker system dial-stdio` on the same channel, so providers need no change. The project folder maps to the folder `devsy up` uses on that machine, `~/.devsy/contexts/<context>/contents/<id>`.

The workspace record holds the provider and machine. The record of both sides is kept in `move-record.json` next to the journal, so that resume, undo and finish can reconnect.

## Compose projects whose folder path changes

Compose keeps host paths in container labels and in the override file devsy generates. For a move to or from a provider with a command channel, the move:

- copies the project folder, and with it every Compose and env file, which must be inside it;
- writes the generated override files on the target, with paths rewritten;
- rewrites `com.docker.compose.project.*`, `devsy.compose.invocation` and `devsy.overlay.structure` on the new containers. The overlay signature is recomputed only after it reproduces the original one, otherwise the move is refused;
- asks Compose on the target for each service's config hash and records it, so that the next `devsy up` keeps the moved containers instead of recreating them;
- keeps image names such as `postgres:16-alpine` on the target, for the same reason.

The `devsy.compose.contract` check is unchanged.
