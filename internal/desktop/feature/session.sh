#!/usr/bin/env bash
share=/usr/local/share/devsy-desktop
# shellcheck disable=SC1091
. "$share/env"

export DISPLAY=:99
state="$HOME/.devsy-desktop"
mkdir -p "$state"
chmod 700 "$state"

exec 9>/tmp/devsy-desktop.lock
flock -n 9 || exit 0

umask 077
if [ ! -s "$state/password" ]; then
    head -c 4096 /dev/urandom | tr -dc 'A-Za-z0-9' | head -c 8 >"$state/password"
fi
vncpasswd="$(command -v tigervncpasswd || command -v vncpasswd)"
"$vncpasswd" -f <"$state/password" >"$state/vncpasswd"

rm -f /tmp/.X99-lock /tmp/.X11-unix/X99
Xtigervnc "$DISPLAY" -geometry "$DESKTOP_RESOLUTION" -depth 24 -localhost -rfbport 5999 \
    -nolisten tcp -SecurityTypes VncAuth -PasswordFile "$state/vncpasswd" 9>&- &

for _ in $(seq 100); do
    xdpyinfo >/dev/null 2>&1 && break
    sleep 0.1
done

dbus-launch --exit-with-session icewm-session 9>&- &
websockify --web "$share/web" 127.0.0.1:14500 127.0.0.1:5999 9>&- &

while sleep 5; do
    if awk '$4 == "01" && $2 ~ /:176F$/ { found = 1 } END { exit !found }' /proc/net/tcp; then
        touch -c /tmp/devsy.activity 2>/dev/null
    fi
done
