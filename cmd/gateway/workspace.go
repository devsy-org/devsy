package gateway

import (
	"fmt"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

// resolveWorkspace finds an existing local workspace by ID in one context.
// It reads records only: nothing is created and no provider is contacted.
func resolveWorkspace(contextName, id string) (*provider.Workspace, error) {
	all, err := workspace.ListLocalWorkspaces(contextName, false)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	for _, ws := range all {
		if ws.ID != id {
			continue
		}
		if ws.IsPlatform() {
			return nil, workspace.ErrPlatformManaged
		}
		if ws.UID == "" {
			return nil, fmt.Errorf("workspace %q has no uid; recreate it with a current devsy", id)
		}

		return ws, nil
	}

	return nil, fmt.Errorf("workspace %q not found in context %q", id, contextName)
}
