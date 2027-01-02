# Workspace limits: keys an agent can use but not read, and hosts it can reach

Status: first version, experimental.

## Goal

An agent working in a workspace can use the person's API keys without seeing
them, and reaches only the hosts the person allows.

## Shape

The limit is a property of a running workspace, set from outside it:

    devsy workspace limit my-app --key anthropic --allow-host registry.npmjs.org
    devsy workspace limit my-app            # what is allowed, what was refused
    devsy workspace limit my-app --off

A property of the workspace, not of an agent task: nothing inside one container
can keep one process from another's network, so anything narrower would be a
convention the agent could ignore. It is not read from `devcontainer.json`,
because the agent can edit that file.

## How it works

Devsy makes an internal Docker network with no route out (`isolated` gateway
mode) and a small proxy container joined to it and to the default bridge. The
workspace is then moved to the internal network only. The proxy is the egress
proxy of Pools (`internal/pool/egress`): it lets through TLS tunnels to allowed
names, refuses private addresses, and for each key serves a route that adds the
key to requests for that one API. The workspace gets a placeholder in the usual
variable and the route as its base URL.

The key is copied into the proxy container. It is not written to the workspace,
to Devsy's records or to a file on the computer outside Docker's own storage.

Setup (image build, features, create commands) runs before the limit is set, so
it has the normal network. The limit survives stop and start. `up --recreate`,
`up --reset`, prebuild and build are refused until the limit is removed, because
they run files the workspace can edit with the normal network. `up` starts the proxy
before the workspace and fails if it is gone. `ssh` does not start a stopped
limited workspace. While a workspace is limited, Devsy forwards none of the
computer's git, Docker, SSH or GPG credentials into it.

`limit` refuses a workspace that could get around it: privileged, sharing the
host or another container's network or processes, with host devices, with
`NET_ADMIN` or similar, with a container runtime socket (or a folder that holds
one), or already holding one of the keys in its environment or secret files.
A bind source cannot be inside a writable bind source of the same workspace
or another Compose service that is being limited. Otherwise a container
could replace the nested source before Docker starts it again. Devsy also
refuses bind sources that resolve through symlinks. These checks do not search
the whole file system.

A new limit replaces the proxy only after the new one is ready.

## Another machine

The limit is the same Docker objects, made on the machine that runs the
workspace. Devsy runs each `docker` command there through the provider's
command, so no new agent command or protocol is needed, and the record of the
limit stays on the computer that set it. The checks of bind sources and runtime
sockets read that machine's files. The proxy image's build context is sent to
that Docker.

A limit needs no process on the computer that set it: the internal network and
the proxy container stay across restarts of the machine.

## Docker Compose projects

All running services in the project join the same internal network and leave
their other networks. A service cannot reach the internet through a sibling.
Service names and network aliases still resolve on the internal network. If
different services have the same alias on different networks, Devsy refuses the
project and names the alias and services. Replicas of a service can share names.

Devsy checks every running service and names the service if it refuses. It
records each container's original networks and aliases before changing them.
Docker keeps the internal network across stop and start. While the limit is
on, `up` uses the saved dev container configuration and starts only existing
project containers attached to the limit network. Devsy checks their bind
sources and runtime settings before starting them. It never reads the current
Compose files or `.env` on this path, and never runs Compose start or stop
hooks. `up --recreate`, `up --reset`, prebuild, build, and changes that need new
secret mounts require removing the limit first.

Stop and delete act on the project's labelled Docker containers. Delete also
removes project-labelled networks, and removes project-labelled volumes only
when requested. `--off` restores the original networks and aliases, including
for services that were stopped after they were limited.

A failed change restores the original networks or keeps the limit in place.
If Devsy cannot finish restoring a limit, it stops the project. Published
ports do not work on the internal network. Devsy warns when it finds them.

## Why not something existing

- Docker Sandboxes (`sbx`) does both, for its own microVMs and its own agent
  images. It does not limit a dev container that Devsy built on a Docker Engine.
- Claude Code and Codex restrict the network of the commands they run
  themselves. That is one agent, configured inside the environment it limits.

## Not in this version

- Kubernetes, Apple containers, and Compose projects on another machine. MicroSandbox is covered in
  [microvm-limits.md](microvm-limits.md).
- Git over HTTPS or SSH with a held key.
- Keys for Codex and Gemini: neither takes its API address from a variable alone.
- Setting the limit from the app, the MCP server or the SDKs. An agent that can
  call the MCP server must not be able to lift its own limit.
- A limit during setup.

## What it does not protect

The agent can send anything it can read to an allowed host, and can use a held
key for any request that API accepts. It can edit the workspace's files,
including `devcontainer.json` and build files that run with the normal network
at the next recreate after the limit is removed. Review its changes first.
