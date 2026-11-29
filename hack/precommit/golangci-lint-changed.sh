#!/usr/bin/env bash
# Pre-commit golangci-lint for the packages of the staged Go files only.
# The stock hook lints ./... on every commit; this one loads and lints just the
# changed packages, reports only lines changed since HEAD, and caps the worker
# count so a commit does not take the whole machine. Set LINT_CONCURRENCY to
# change the cap. Several agents commit at once, so parallel runs are allowed. Flags (arguments that are not .go files) pass through.
set -euo pipefail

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

packages=()
while IFS= read -r dir; do
    packages+=("$dir")
done < <(printf '%s\n' "${dirs[@]}" | sort -u)

exec golangci-lint run \
    --allow-parallel-runners \
    --concurrency "${LINT_CONCURRENCY:-3}" \
    --new-from-rev HEAD \
    --fix \
    ${flags[@]+"${flags[@]}"} \
    "${packages[@]}"
