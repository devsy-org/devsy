package workspace

import (
	"encoding/base64"
	"encoding/json"

	"github.com/devsy-org/devsy/internal/token"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
)

func stdioHostKeyToken(ws *provider.Workspace) string {
	encoded, err := hostKeyToken(ws)
	if err != nil {
		log.Warnf("using a temporary SSH host key: %v", err)
	}
	return encoded
}

func hostKeyToken(ws *provider.Workspace) (string, error) {
	dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
	if err != nil {
		return "", err
	}
	hostKey, err := devssh.GetHostKeyBase(dir)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(token.Token{HostKey: hostKey})
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}
