package workspace

import (
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

// Errors returned by the by-UID lookup.
var (
	ErrUIDNotFound     = errors.New("no workspace has that uid")
	ErrUIDAmbiguous    = errors.New("more than one workspace has that uid")
	ErrPlatformManaged = errors.New("platform-managed workspaces cannot be shared")
)

// FindByUID returns the persisted workspace record with the given UID in one
// explicit context. It reads local records only and never creates one, so it
// does no provider work. A UID that is missing, duplicated or owned by a
// platform workspace is an error.
func FindByUID(contextName, uid string) (*providerpkg.Workspace, error) {
	if uid == "" {
		return nil, fmt.Errorf("%w: empty uid", ErrUIDNotFound)
	}
	all, err := ListLocalWorkspaces(contextName, false)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	var found *providerpkg.Workspace
	for _, ws := range all {
		if ws.UID != uid {
			continue
		}
		if found != nil {
			return nil, ErrUIDAmbiguous
		}
		found = ws
	}
	if found == nil {
		return nil, ErrUIDNotFound
	}
	if found.IsPlatform() {
		return nil, ErrPlatformManaged
	}

	return found, nil
}

// LoadClientByUID resolves the workspace by UID in the config's context and
// returns its client. The ID is looked up only after the UID matched, and the
// loaded record's UID is checked again, so a rename is followed while a
// delete and recreate under the same name is not.
func LoadClientByUID(devsyConfig *config.Config, uid string) (client.BaseWorkspaceClient, error) {
	ws, err := FindByUID(devsyConfig.DefaultContext, uid)
	if err != nil {
		return nil, err
	}
	resolved, err := loadExistingWorkspace(devsyConfig, ws.ID, false)
	if err != nil {
		return nil, err
	}
	if resolved.workspace.UID != uid {
		return nil, ErrUIDNotFound
	}

	return getWorkspaceClient(
		devsyConfig, resolved.provider, resolved.workspace, resolved.machine,
	)
}
