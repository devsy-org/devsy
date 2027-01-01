# Local pool socket

Send one newline-terminated JSON request with `v: 1` per connection. The
server allows 10 seconds to read it and 5 seconds to write each response
frame. Clients must keep their write side open while a run is active: the
server ignores bytes after the first request line and treats EOF, including a
half-close, as a disconnect. An owner disconnect interrupts an active run.
A follower disconnect does not.
An `end` request is `{"v":1,"op":"end","session":"<id>","reason":"interrupted"}`,
and `interrupted` is the only reason, so it may be omitted. For an active run it takes
a follower slot, cancels the run, and returns the run's terminal frame, which
is `exit` or `error`. For a session that already ended or is reclaiming it
returns the recorded `exit`. Otherwise it interrupts a session that has no
connected owner.
A run allows four followers, including pending `end` requests, with at most
16 followers across the pool. If either limit is full, `end` returns
`pool_full` without cancelling the owner's job.
With `maxQueued` above zero, an admitted run waits in `queued` until a slot is free, and
running and waiting jobs together are limited to `maxConcurrent` plus `maxQueued`.
A session left in `reclaiming` still counts against capacity until cleanup succeeds.
The daemon retries due reclaims while serving.
The session TTL starts at promotion and includes time spent spawning.
When it expires, the daemon cancels the run and records `ttl`. An unowned
session in `ready` or `idle` can end sooner with reason `idle`.
If the end transition fails after the outcome is recorded, replay still returns
that outcome. A sweep finishes ending the session once the run owner is gone.

A `run` request with `"detach": true` answers with one `accepted` frame, or an
`error` frame, and closes. The job does not depend on the connection. It always
records a patch when the workspace can be exported, and its frames are saved to
`outputs/<session>.jsonl` in the pool directory until the session record is
removed. A detached run cannot join a running job that is not detached.

A `logs` request names a `session` or a `request_id`. For a running job it
follows the run like a duplicate `run`, so closing it does not cancel the job.
For an ended detached job it replays the saved frames.

| Frame | Fields and meaning |
| --- | --- |
| `accepted` | Session ID, request ID, state at acceptance, and whether the key already exists. |
| `state` | Session ID and current state. |
| `stdout`, `stderr` | Base64-encoded output, sent while the job runs. The pool keeps the newest 2 MiB for a connection that joins later. A provider that cannot report output as it arrives sends the last 1 MiB of each stream after execution. |
| `patch` | Base64 chunks of a `git apply` patch, sent when the request has `"patch": true`. One empty frame means no changes. |
| `patch_error` | `message` says why the requested patch could not be produced. |
| `exit` | Terminal. Session ID, code, duration, end reason, and audit path. `message` is set when the pool shut down while the job ran; the output so far precedes it. Job timeout is 124, interruption is 130, and session TTL expiry is 1. |
| `error` | Terminal. `code` and `message`; see below. |
| `list` | At most 1000 records. Active sessions come first, then newest first within each group. `truncated: true` means some records were omitted. |
| `status`, `pong` | A session record with current state, or a ping acknowledgement. |

| Error code | Meaning |
| --- | --- |
| `invalid_request` | Invalid or incomplete request, missing session, or workspace configuration refused before admission. |
| `unavailable` | Runs are not enabled in this build. No work is admitted. |
| `pool_full` | Pool capacity or the run follower limit was reached. |
| `enforcement_failed` | Workspace egress could not be enforced. |
| `spawn_failed` | The pool could not complete the run. |
| `spawn_timeout` | Workspace preparation or start deadline expired. If already admitted, the recorded end reason is `failed`. |
| `shutting_down` | The pool is shutting down. |
| `internal_error` | The server could not complete the request. |
