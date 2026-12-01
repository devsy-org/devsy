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
A session left in `reclaiming` still counts against capacity until cleanup succeeds, such as during a restart sweep; this daemon does not schedule retries while serving.
If every write of the end state panics after the outcome is recorded, the session retains its last committed state until startup reconciliation can finish the transition, and replay still returns the recorded outcome.

| Frame | Fields and meaning |
| --- | --- |
| `accepted` | Session ID, request ID, state at acceptance, and whether the key already exists. |
| `state` | Session ID and current state. |
| `stdout`, `stderr` | Base64-encoded output tails emitted after execution. |
| `exit` | Terminal. Session ID, code, duration, end reason, and audit path. Timeout is 124 and interruption is 130. |
| `error` | Terminal. `code` and `message`; see below. |
| `list` | At most 1000 records. Active sessions come first, then newest first within each group. `truncated: true` means some records were omitted. |
| `status`, `pong` | A session record with current state, or a ping acknowledgement. |

| Error code | Meaning |
| --- | --- |
| `invalid_request` | Invalid or incomplete request or missing session. |
| `unavailable` | Runs are not enabled in this build. No work is admitted. |
| `pool_full` | Pool capacity or the run follower limit was reached. |
| `enforcement_failed` | Workspace egress could not be enforced. |
| `spawn_failed` | The pool could not complete the run. |
| `spawn_timeout` | Workspace start deadline expired. The recorded end reason is `failed`. |
| `shutting_down` | The pool is shutting down. |
| `internal_error` | The server could not complete the request. |
