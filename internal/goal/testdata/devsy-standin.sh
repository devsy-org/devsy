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
    test "$provider" = "${GOAL_WORKSPACE_PROVIDER:-}"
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
    'agent wait') exit "$(cat "$state/stand-in.exit")" ;;
    'agent logs') cat "$state/stand-in.log" ;;
    'agent status')
        code=$(cat "$state/stand-in.exit")
        status="done"
        if [ "$code" -eq 10 ]; then status=waiting; elif [ "$code" -ne 0 ]; then status=failed; fi
        printf '[{"name":"attempt-1","status":"%s","exitCode":%s}]\n' "$status" "$code"
        ;;
    *) exit 64 ;;
esac
