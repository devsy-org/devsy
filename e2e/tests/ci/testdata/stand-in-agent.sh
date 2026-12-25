#!/bin/sh
set -eu

task=${1:-"stand-in task"}
mode=${STANDIN_MODE:-done}
variant=${STANDIN_VARIANT:-1}
session=standin-$variant-$$

emit() {
    printf '{"type":"%s","session":"%s","detail":"%s"}\n' "$1" "$session" "$2"
}

if [ -n "${STANDIN_REQUIRE_TOKEN:-}" ] && [ -z "${STANDIN_TOKEN:-}" ]; then
    emit auth_failed "STANDIN_TOKEN is not set"
    exit 4
fi

git rev-parse --is-inside-work-tree >/dev/null
emit started "variant $variant"
sleep "${STANDIN_SLEEP:-1}"

case $mode in
    noop)
        emit result "no changes"
        exit 0
        ;;
    wait)
        emit waiting_for_input "which approach should I take?"
        if ! read -r answer; then
            exit 3
        fi
        emit input_received "ok"
        ;;
    hang)
        emit working "never finishes"
        while :; do sleep 60; done
        ;;
esac

mkdir -p stand-in
i=0
while [ "$i" -lt "$variant" ]; do
    i=$((i + 1))
    printf 'line %s from variant %s\n' "$i" "$variant" >>stand-in/notes.txt
done
printf '%s\n' "$task" >stand-in/task.txt
printf 'variant %s\n' "$variant" >stand-in/shared.txt
emit edited "stand-in/"

if [ "$mode" = fail ]; then
    emit error "simulated failure with uncommitted edits"
    exit 1
fi

git add -A stand-in
git -c user.name=stand-in -c user.email=stand-in@example.invalid commit -q -m "stand-in variant $variant"
emit result "committed $(git rev-parse --short HEAD)"
