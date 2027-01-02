#!/bin/sh
set -eu

if ! command -v npm >/dev/null 2>&1 && [ -s /usr/local/share/nvm/nvm.sh ]; then
    PATH="/usr/local/share/nvm/current/bin:$PATH"
fi
if ! command -v npm >/dev/null 2>&1; then
    echo "Grok Build needs npm. Add ghcr.io/devcontainers/features/node to the dev container." >&2
    exit 1
fi

case "$(uname -m)" in
    x86_64 | amd64) arch=x64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *)
        echo "Grok Build has no Linux build for $(uname -m)." >&2
        exit 1
        ;;
esac

version="${VERSION:-latest}"
matches="$(npm view "@xai-official/grok@${version}" version)"
version="$(printf '%s\n' "$matches" | tail -n 1 | awk '{print $NF}' | tr -d "'")"
if [ -z "$version" ]; then
    echo "No Grok Build release matches ${VERSION:-latest}." >&2
    exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work"
npm pack --silent "@xai-official/grok-linux-${arch}@${version}" >/dev/null
tar -xzf ./*.tgz
node -e 'const fs = require("fs"), zlib = require("zlib"); fs.writeFileSync("grok", zlib.brotliDecompressSync(fs.readFileSync("package/bin/grok.br")))'
install -m 0755 grok /usr/local/bin/grok
/usr/local/bin/grok --version
