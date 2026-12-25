# AGENTS.md

---

## Environment Setup

Devsy is a monorepo with a Go-based CLI and an Electron-based Svelte 5 desktop application.

### Prerequisites and Tooling

Toolchain is managed by mise. Install mise using `curl https://mise.run | sh`. Install toolchain dependencies with `mise install`.

---

## Repository layout

- Keep `main.go` as the entry point that calls `cmd.Execute()`. Keep Cobra commands in `cmd/` focused on parsing flags, calling packages, and presenting results.
- Put new library code in `internal/` unless another repository needs to import it. Use `pkg/` for shared packages that need a public import path. `go test ./hack/layout` enforces this; `hack/layout/pkg-pending.txt` lists the packages still to move and only shrinks. Move one with `go run ./hack/movepkg pkg/name`.
- devsy-org/providers imports `cmd`, `e2e/framework`, `logging`, `logging/redact`, `pkg/client`, `pkg/client/clientimplementation`, `pkg/command`, `pkg/config`, `pkg/devcontainer/config`, `pkg/driver`, `pkg/encoding`, `pkg/log`, `pkg/provider`, `pkg/random`, `pkg/ssh`, `pkg/ssh/server`, and `pkg/workspace`. Keep those import paths. `hack/apicontract/contract_test.go` lists every package-level name it uses from them: keep those names and their signatures, and search devsy-org/providers before removing a method or field of a listed type. Everything else in those packages may change or go. Regenerate the list with `go run ./hack/apicontract -providers ../providers` when the providers start using a new name. Keep `logging/` as a separate Go module.
- Other tools drive the CLI. `internal/toolcontract/contract.yaml` lists the commands, flags, output fields, exit codes and error codes they depend on, and `go test ./internal/toolcontract` and the `tool-contract` e2e suite check it. Removing or changing an entry is a breaking change: say so in the commit and update `sites/docs-devsy-sh/content/docs/developing-in-workspaces/use-from-other-tools.mdx`.
- Keep imports pointing from commands to libraries. Production code in `pkg/` and `internal/` must not import `cmd/`; production code in `cmd/`, `pkg/`, and `internal/` must not import tooling in `hack/` or suites in `e2e/`.
- Put test fixtures in `testdata/` and shared test helpers in `internal/`. Keep CI, release, and license tooling in `hack/`.
- Do not commit built binaries or build output. Keep generated build artifacts in ignored directories such as `dist/`.

---

## Common Developer Commands

`mise tasks` shows developer commands. The most common tasks:

### CLI (Go) Development

- **Tidy Go modules**: `mise run cli:tidy`
- **Lint CLI**: `mise run cli:lint` and `mise run cli:lint:ci` (or `mise run cli:lint:fix` to apply fixes)
- **Format CLI**: `mise run cli:format`
- **Run unit tests**: `mise run cli:test` (writes coverage to `dist/profile.out`; a `dist` directory is required, e.g. `mkdir -p dist`)
- **Build development binary**: `mise run cli:build:dev` (output under `dist/devsy-dev_linux_amd64_v1/`)

### Desktop (Electron/Svelte 5) Development

- **Verify desktop code quality**: `mise run desktop:check` (Svelte check and TypeScript compiler)
- **Run desktop unit tests**: `mise run desktop:test`
- **Run desktop E2E (Playwright) tests**: `mise run desktop:test:e2e`

### The two Linux binaries

Workspaces get `devsy-agent-linux-<arch>.bin`, built from `cmd/devsy-agent`. It holds only the commands that run inside a workspace, so register such a command in `cmd/internal/inworkspace`. Remote machines get the full `devsy-linux-<arch>`.

A release asset whose name ends in `<os>-<arch>` is taken for the CLI by `devsy update`, so only the CLI may have such a name.

The host looks for the workspace agent in this order: `DEVSY_AGENT_BINARY`, a `devsy-agent-linux-<arch>.bin` file next to the running `devsy` program, a download from the agent URL, then the full binary. Development builds with no agent URL skip the download.

### Local Development: Agent Binary URL (`DEVSY_AGENT_URL`)

`DEVSY_AGENT_URL` overrides the URL the host downloads the agent binary from. By default the host fetches the agent binary from the published GitHub release; for local development testing, point it at a locally served binary instead.

Resolution order (`internal/options/resolve.go`): the `DEVSY_AGENT_URL` environment variable, then the `AGENT_URL` context option, then the GitHub release default.

Setting `DEVSY_AGENT_URL` has two side effects in `internal/agent/inject.go`: the host downloads the agent binary from the override URL (`PreferDownloadFromRemoteUrl = true`) and skips the remote version check (`SkipVersionCheck = true`), so a locally built development binary works without a matching released version.

Local setup:

```bash
# 1. Build the agent binary for the workspace's Linux arch (output: dist/devsy-dev_linux_amd64_v1/devsy-linux-amd64).
mise run cli:build:dev

# 2. Serve the built binaries over HTTP.
mkdir -p bin
cp dist/devsy-dev_linux_amd64_v1/devsy-linux-amd64 bin/
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/devsy-agent-linux-amd64.bin ./cmd/devsy-agent
python3 -m http.server 8080 --directory bin

# 3. Point Devsy at the local server.
export DEVSY_AGENT_URL=http://localhost:8080/
```

The agent binary runs inside the (Linux) workspace, so it is a Linux binary (`devsy-linux-amd64`) even when developing on macOS or Windows. The e2e suite uses the same pattern automatically through `framework.ServeAgent()` (`e2e/framework/server_utils.go`), which serves a `bin/` directory under `/files/` and sets `DEVSY_AGENT_URL` on non-Linux hosts.

---

## Testing and Headless Verification

When testing local external providers with `--disable-daemon`, verify that startup and workspace logs pass configured options to the runtime subprocess and that the serialized agent payload excludes them. Include a host secret with the same name to check the local SSH session handoff. Provider options can contain host credentials.

### Headless / Xvfb Requirements

Desktop tests run inside an Electron browser environment. In headless or container environments, Electron commands require an `xvfb-run` prefix to emulate a display server:

```bash
xvfb-run mise run desktop:test # Desktop unit tests headlessly

xvfb-run mise run desktop:test:e2e # Desktop E2E tests headlessly
```

### E2E (Ginkgo) Tests

Devsy uses [Ginkgo](https://onsi.github.io/ginkgo/) for Go E2E and integration tests.

- **All E2E tests**: `mise run cli:test:e2e`
- **A focused test suite**: `mise run cli:test:e2e:suite "suite-name"`
- **A specific test pattern**: `mise run cli:test:e2e:focus "test-pattern"`

---

## MicroSandbox E2E Pins

`e2e/tests/up/microsandbox_session.go` pins the external provider release. Renovate
tracks that source. When updating it, check the provider's runtime requirement
and qualified executable and firmware pair. Update `hack/microsandbox/install.go`,
its tests, the external runtime minimum in `e2e/tests/up/microsandbox_session.go`,
the release bundle cache in `.github/workflows/pr-ci.yml`, and the external
provider minimum in `sites/docs-devsy-sh/content/docs/managing-providers/microsandbox.mdx`
together. `TestMicrosandboxPins` checks those runtime values with
`go test ./hack/microsandbox -run TestMicrosandboxPins`.
The Linux CI bundle uses msb 0.8.7 and `libkrunfw.so.5.6.1`. Keep the
built-in driver's ownership synchronization and explicit recreation minimums
separate from the external provider minimum. The docs page lists each check.
The prefetch helper reads runtime asset names and checksums from the published provider manifest.
Run the real VM specs on Linux with KVM before claiming parity.

---

## Code Style and Quality

### Go Code Style

- **Idiomatic**: Focus on simplicity, reliability, and efficiency when writing clear, idiomatic Go code.
- **Style Guide**: Use the Uber style guide https://github.com/uber-go/guide/blob/master/style.md.
- **Unit Testing**: Prefer using [testify suite](https://github.com/stretchr/testify#suite-package) (`testify/suite`) for writing unit tests.
- **Linter**: `golangci-lint` via `mise run cli:lint` (or `mise run cli:lint:fix`). Run `mise run cli:lint:ci` before pushing changes.
- **New and changed code must pass every rule in `.golangci.yaml`.** CI reports only changed lines, so `mise run cli:lint` also lists older findings. Fix the older findings in code you are already changing when the fix stays small. Packages listed in `hack/lint-clean-packages.txt` must have no findings at all; add a package to the list when you clear its last one.
- **Design limits**: keep functions within cognitive complexity 15 and cyclomatic complexity 8, at most 4 parameters, 3 results, 3 levels of nesting and 500 lines of code per non-test file. Split by responsibility instead of passing boolean control flags.
- **Dependency direction** (`depguard`): only `cmd/` may import `internal/pool`; Cobra stays in `cmd/`, `internal/clihelp`, `internal/flags` and `internal/telemetry` among production code; `pkg/config` and `internal/types` import no other Devsy package except `internal/types` and `internal/version`.

### TypeScript / Svelte Code Style

Biome formats and checks web frontend files.

---

## Pull Request and Commit Guidelines

1. **Contributor License Agreement (CLA)**: All contributors sign the CLA.
2. **Commit messages**: Conventional Commits, with a concise subject line.
3. **Commit signing**: All commits are required to be signed.
4. **Branch name**: Branch should be named according to the task.
5. **Pre-commit checks**: Linters, checkers, and relevant unit tests run before pushing. `prek` (a pre-commit hook manager) manages them. Run `mise run setup` once per clone to install the pre-commit and commit-msg hooks.
