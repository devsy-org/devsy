#!/usr/bin/env bash
# Pre-commit check for the Go files in a commit. The stock hook lints ./... on
# every commit. This one runs two cheaper steps:
#   1. A compile-only typecheck of the whole root module, tests included, so a
#      change that breaks a package that depends on a staged one still fails.
#      It does not link, and a warm build cache makes it take seconds.
#   2. golangci-lint on the packages of the staged files only, reporting just
#      lines changed since HEAD.
# Both steps cap their workers so a commit does not take the whole machine; set
# LINT_CONCURRENCY to change the cap (default 3). Several agents commit at
# once, so parallel lint runs are allowed. Flags (arguments that are not .go
# files) pass through to golangci-lint.
set -euo pipefail

# Run from the physical repository root. A path through a symlink such as
# /tmp makes --new-from-rev compare mismatched paths and drop every issue.
cd -P "$(git rev-parse --show-toplevel)"

in_root_module() {
    local dir=$1
    while [[ $dir != "." && $dir != "/" ]]; do
        [[ -f $dir/go.mod ]] && return 1
        dir=$(dirname "$dir")
    done
    return 0
}

flags=()
dirs=()
for arg in "$@"; do
    case "$arg" in
        *.go)
            dir=$(dirname "$arg")
            if in_root_module "$dir"; then
                dirs+=("./$dir")
            fi
            ;;
        *) flags+=("$arg") ;;
    esac
done

if [[ ${#dirs[@]} -eq 0 ]]; then
    exit 0
fi

workers=${LINT_CONCURRENCY:-3}

export GOMAXPROCS=$workers
if ! go list -test -export -f '{{.ImportPath}}' ./... >/dev/null; then
    echo "typecheck failed: a staged change breaks a package that builds it" >&2
    exit 1
fi

# golangci-lint exits 7 when a staged package has no Go files for this platform,
# for example when every file is excluded by a build tag, and then reports
# "0 issues" for the other staged packages too. Lint only the staged directories
# that go list returns for this platform.
buildable=$(go list -f '{{.Dir}}' ./...)
packages=()
while IFS= read -r dir; do
    rel=${dir#./}
    abs=$PWD/$rel
    [[ $rel == . ]] && abs=$PWD
    if grep -Fxq -- "$abs" <<<"$buildable"; then
        packages+=("$dir")
    else
        echo "skipping $dir: no Go files for this platform" >&2
    fi
done < <(printf '%s\n' "${dirs[@]}" | sort -u)

if [[ ${#packages[@]} -eq 0 ]]; then
    exit 0
fi

exec golangci-lint run \
    --allow-parallel-runners \
    --concurrency "$workers" \
    --new-from-rev HEAD \
    --fix \
    ${flags[@]+"${flags[@]}"} \
    "${packages[@]}"
