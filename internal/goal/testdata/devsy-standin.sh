#!/bin/sh
set -eu
context=${DEVSY_CONTEXT:-}
provider=${DEVSY_PROVIDER:-}
while [ "$#" -gt 0 ]; do
    case "$1" in
        --context=*) context=${1#*=} ;;
        --provider=*) provider=${1#*=} ;;
        --context)
            context=$2
            shift
            ;;
        --provider)
            provider=$2
            shift
            ;;
        --result-format=* | --log-format=*) ;;
        *) break ;;
    esac
    shift
done
operation="$1 $2"
shift 2
if [ "$operation" = 'workspace exec' ] && [ "$1" = 'source-workspace' ]; then
    test "$context" = "$GOAL_SOURCE_CONTEXT"
    test "$provider" = "$GOAL_SOURCE_PROVIDER"
    cd "$GOAL_SOURCE_DIR"
else
    test "$context" = "${GOAL_WORKSPACE_CONTEXT:-}"
    case " $* " in
        *-c[0-9]' '*) test "$provider" = "${GOAL_CHECK_PROVIDER:-${GOAL_WORKSPACE_PROVIDER:-}}" ;;
        *) test "$provider" = "${GOAL_WORKSPACE_PROVIDER:-}" ;;
    esac
fi
state=.git/goal-tools
case "$operation" in
    'workspace up')
        case " $* " in
            *' --restrict-host-access '*) ;;
            *)
                echo 'the generated workspace must refuse host access'
                exit 1
                ;;
        esac
        if [ -f .devcontainer/devcontainer.json ]; then
            echo 'dev container asks for access to the host: initializeCommand runs on the host'
            exit 1
        fi
        ;;
    'workspace exec')
        while [ "$1" != -- ]; do shift; done
        shift
        exec "$@"
        ;;
    'workspace delete') ;;
    'agent start')
        while [ "$1" != --agent ]; do shift; done
        code=0
        sh -c "${2#*=}" >"$state/stand-in.log" 2>&1 || code=$?
        printf '%s\n' "$code" >"$state/stand-in.exit"
        ;;
    'agent wait')
        code=$(cat "$state/stand-in.exit")
        status="done"
        question=""
        if [ "$code" -eq 10 ]; then
            status=waiting
            question=',"question":"Which format?"'
        elif [ "$code" -ne 0 ]; then
            status=failed
        fi
        printf 'waiting for %s\n' "$2" >&2
        printf '{"workspace":"%s","name":"%s","status":"%s","exitCode":%s%s}\n' \
            "$1" "$2" "$status" "$code" "$question"
        test "$code" -eq 0
        ;;
    'agent logs') cat "$state/stand-in.log" ;;
    *) exit 64 ;;
esac
