# SDK conformance cases

`cases.json`, `setup-status.json`, `agent-setup.json`, `inbox-cases.json`, `discard-cases.json`,
`matrix.json` and `fork-cases.json` describe how the SDKs drive the `devsy` CLI.
The Go, TypeScript and Python test suites run every case against a fake CLI, so a change
to one SDK's behavior fails until the case and the other SDKs match it.

`startup-plan-cases.json` checks `config plan` arguments, the declared lifecycle
and the connection boundary in Go, TypeScript and Python. The preview does not start a workspace.

| Field | Meaning |
| --- | --- |
| `operation`, `input` | The SDK call to make |
| `client` | Client options |
| `replies` | What the fake CLI prints and how it exits, one per run |
| `calls` | The arguments of each run, in order |
| `result`, `error`, `stderr` | What the caller must see |

The fork cases use `@checkout@` for the absolute path to `fork checkout` under
each test runner's working directory. The fake CLI does not create that folder.

`goal-ref-cases.json` covers local Git verification separately. Its `args`
list gives the expected arguments after the standard SDK flags. A `null` value
means the SDK must reject the input before starting the CLI. The suites check
that an operational failure or malformed response never triggers a retry.

## Verify evidence with the real CLI

These opt-in tests call `devsy agent verify` on a copy of the shared
[`goal-evidence`](testdata/goal-evidence/) fixture in a temporary path with spaces.
They check delivery, matching non-delivery, changed and missing evidence, and
unreadable records. They do not need a workspace, Docker, a registry, a provider
or credentials.

With the SDK test dependencies installed, run these commands from the repository
root. Point `DEVSY_SDK_E2E_BINARY` at the absolute path to a built Devsy CLI
(1.39.0 or later):

```sh
export DEVSY_SDK_E2E_BINARY=/absolute/path/to/devsy
(cd sdk/go && go test -count=1 -run '^TestVerifyGoalCLI' .)
(cd sdk/typescript && node --test test/verify-goal-cli.test.ts)
(cd sdk/python && uv run pytest tests/test_verify_goal_cli.py)
```

These commands run only the evidence tests. Unset `DEVSY_SDK_E2E_BINARY`
to check that they skip.
