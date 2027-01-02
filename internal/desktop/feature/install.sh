#!/usr/bin/env bash
set -euo pipefail

# shellcheck disable=SC1091
. /etc/os-release
case " ${ID:-} ${ID_LIKE:-} " in
    *" debian "* | *" ubuntu "*) ;;
    *)
        echo "The Devsy desktop needs a Debian or Ubuntu image, not ${PRETTY_NAME:-this one}." >&2
        exit 1
        ;;
esac

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
    tigervnc-standalone-server tigervnc-tools novnc websockify icewm xterm \
    dbus-x11 xdotool x11-utils imagemagick fonts-dejavu

if [ "${BROWSER:-true}" = "true" ]; then
    if [ "${ID:-}" = "debian" ]; then
        apt-get install -y --no-install-recommends chromium
        mkdir -p /etc/chromium.d
        # shellcheck disable=SC2016
        printf 'export CHROMIUM_FLAGS="$CHROMIUM_FLAGS --no-sandbox --no-first-run"\n' >/etc/chromium.d/devsy
    else
        echo "Skipping the browser: ${PRETTY_NAME:-this image} has no Chromium package that runs in a container."
    fi
fi

rm -rf /var/lib/apt/lists/*

share=/usr/local/share/devsy-desktop
mkdir -p "$share/web"
cp start.sh session.sh "$share/"
install -m 0755 devsy-desktop /usr/local/bin/devsy-desktop
chmod 0755 "$share/start.sh" "$share/session.sh"

ln -sfn /usr/share/novnc/* "$share/web/"
cp index.html "$share/web/index.html"

{
    printf 'DESKTOP_USER=%q\n' "${_REMOTE_USER:-root}"
    printf 'DESKTOP_RESOLUTION=%q\n' "${RESOLUTION:-1440x900}"
} >"$share/env"
