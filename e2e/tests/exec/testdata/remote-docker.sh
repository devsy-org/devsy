#!/bin/sh
set -eu

case "$1:$#" in
    ps:1 | info:1) exit 0 ;;
    version:* | --version:*)
        printf 'Docker version 29.0.0\n'
        exit 0
        ;;
esac

trace="$FIXTURE_DIR/docker-calls"
state=running
if [ -e "$trace" ]; then
    state=$NEXT_STATE
fi

case "$state" in
    before-injection)
        state=running
        if [ "$(grep -c '^inspect$' "$trace")" -ge 2 ]; then state=exited; fi
        ;;
    after-injection | gone-after-injection)
        state=running
        if grep -q '^exec$' "$trace"; then
            state=exited
            if [ "$NEXT_STATE" = gone-after-injection ]; then state=missing; fi
        fi
        ;;
    *)
        if [ "$1" = inspect ] && [ "$(cat "$trace")" = ps ]; then
            state=running
        fi
        ;;
esac
printf '%s\n' "$1" >>"$trace"

case "$1" in
    ps)
        if [ "$state" != missing ]; then
            printf 'remote-fixture\n'
        fi
        ;;
    inspect)
        printf '[{"Id":"remote-fixture","State":{"Status":"%s"},"Config":{}}]\n' "$state"
        ;;
    exec)
        [ "$state" = running ] || exit 1
        shift
        if [ "$1" = -i ]; then shift; fi
        [ "$1" = -u ] && [ "$3" = remote-fixture ] || exit 1
        shift 3
        [ "$1" = sh ] && [ "$2" = -c ] || exit 1
        fixture_path=$(printf '%s' "$FIXTURE_DIR" | sed 's/[&|\\]/\\&/g')
        command=$(printf '%s' "$3" | sed "s|/usr/local/bin|$fixture_path|g")
        exec sh -c "$command"
        ;;
    *)
        printf 'Unexpected Docker command: %s\n' "$1" >&2
        exit 1
        ;;
esac
