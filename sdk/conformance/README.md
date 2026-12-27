# SDK conformance cases

`cases.json` is the shared description of how the SDKs drive the `devsy` CLI.
The Go, TypeScript and Python test suites run every case against a fake CLI, so a change
to one SDK's behavior fails until the case and the other SDKs match it.

| Field | Meaning |
| --- | --- |
| `operation`, `input` | The SDK call to make |
| `client` | Client options |
| `replies` | What the fake CLI prints and how it exits, one per run |
| `calls` | The arguments of each run, in order |
| `result`, `error`, `stderr` | What the caller must see |
