#!/usr/bin/env bash
share=/usr/local/share/devsy-desktop
# shellcheck disable=SC1091
. "$share/env"

log=/tmp/devsy-desktop.log
if [ "$(id -u)" = "0" ] && [ "$DESKTOP_USER" != "root" ]; then
    touch "$log" && chown "$DESKTOP_USER" "$log"
    su "$DESKTOP_USER" -s /bin/bash -c "setsid '$share/session.sh' >>'$log' 2>&1 </dev/null &"
else
    setsid "$share/session.sh" >>"$log" 2>&1 </dev/null &
fi

exec "$@"
