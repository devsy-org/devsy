# Workspace limits inside microVMs

Status: first version, experimental. Needs a MicroSandbox provider that supports it.

## Goal

`devsy workspace limit` gives a microsandbox workspace what it gives a Docker
one: held keys the agent cannot read, only the allowed hosts, and a record of
what was refused.

## What a trial with msb 0.8.7 showed

- msb's own allow rules and `--secret` held against the bypass attempts tried.
- Network rules cannot change on an existing sandbox.
- Refusals are logged only at debug level, and raw TCP refusals not at all.
- `--no-net --vsock <socket>:<port>` works, and a disk snapshot can start a new
  sandbox.
- `allow@host:tcp:PORT` also reaches that port on every host address.

## Shape

The limited sandbox's network denies everything. Its only way out is one vsock port,
which msb connects to a Unix socket on the computer. Behind the socket is the
egress proxy Devsy already uses for Docker limits (`internal/pool/egress`), so
the allow list, key routes, private address refusal and refusal records are the
same code. Keys stay in the proxy process on the computer and never enter the
sandbox.

Inside the sandbox, the Devsy agent listens on loopback and copies each
connection to the vsock port. The proxy and key variables point there. An agent
that stops or replaces this forwarder loses its network and gains nothing.

## Changes

- Runtime protocol: `Confine(workspace, socket, port)` and `Release(workspace)`,
  behind a `confine` capability. A driver without it is refused as today.
- microsandbox provider: `Confine` stops the sandbox, snapshots its disk and
  creates it again from the snapshot with the same mounts, resources and labels
  plus `--no-net --vsock`. It removes the old sandbox only after the new one
  starts, and keeps the snapshot until then. `Release` does the reverse.
- Devsy: one proxy process per limited workspace, started by `limit` and `up`,
  stopped by `stop`, `delete` and `limit --off`.

## Limits of this design

- Applying or removing a limit restarts the sandbox, so running processes stop.
  The command says so and asks first on a terminal.
- Anything that ignores the proxy variables has no network.
- Setup runs before the limit, with the normal network, as with Docker.
- SSH to other hosts does not work while limited.
