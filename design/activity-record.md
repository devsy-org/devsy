# Activity record: what happened in the workspaces of one computer

Status: first version, experimental.

## Goal

A summary of what happened, that a person can read and that another program can
copy in batches. Full command output and logs stay on the computer.

## Reading it

    devsy activity list --after N [--limit M] [--workspace name] --result-format json

    {"log": "…", "first": 1, "next": 12, "events": [ … ]}

There is one record per computer, so one sequence covers all workspaces. Pass
`next` as the next `--after`. `log` changes when the record is reset. When
`first` is above `--after` plus one, older events were dropped.

## Events

Each event has `id`, `seq`, `time` (UTC), `kind`, `workspace` (`uid`, `name`,
`context`), `actor` (`type` of `user` or `agent`, and `name`), `outcome` (`ok`
or `failed`), `isolation` (`container` or `microvm`) and `detail`.

Kinds: `workspace.create`, `workspace.start`, `workspace.stop`,
`workspace.delete` and `command.run`. A command records only the program's name
and exit code, because arguments can hold secrets. A command line that is more
than a plain program is recorded as `shell`.

The actor is the computer's user, `agent`/`mcp` for the MCP server, or the value
of `DEVSY_ACTOR`, written as `user:name` or `agent:name`. It is a label, not
proof of who acted.

## Storage

JSON lines in the Devsy state folder, readable only by the user. At 8 MiB the
older half is dropped.

## Not recorded yet

Allowed and refused network connections, the use of a held key, and commands
typed in an interactive shell. The kinds `network.allow`, `network.deny` and
`secret.use` and the outcome `denied` are reserved for them. The record is not
tamper-proof: anyone who can write the user's files can change it.
