set -eu

install -m 755 devsy-linux /usr/local/bin/devsy
printf '#!/bin/sh\nexit 0\n' > /usr/local/bin/docker
chmod 755 /usr/local/bin/docker
devsy provider add docker
mkdir -p "$HOME/.devsy/contexts/default/workspaces/wsl-demo"
cat > "$HOME/.devsy/contexts/default/workspaces/wsl-demo/workspace.json" <<'JSON'
{"id":"wsl-demo","uid":"default-ws-12345","context":"default","provider":{"name":"docker"},"source":{"gitRepository":"https://github.com/devsy-org/devsy"},"lastUsed":"2026-12-28T12:00:00Z","creationTimestamp":"2026-12-28T12:00:00Z"}
JSON
