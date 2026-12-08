package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

// Errors returned by the by-UID lookup.
var (
	ErrUIDNotFound     = errors.New("no workspace has that uid")
	ErrUIDAmbiguous    = errors.New("more than one workspace has that uid")
	ErrPlatformManaged = errors.New("platform-managed workspaces cannot be shared")
	// ErrScanIncomplete means a record could not be read, so a missing UID
	// does not prove the workspace is gone.
	ErrScanIncomplete = errors.New("workspace scan was incomplete")
)

// FindByUID returns the persisted workspace record with the given UID in one
// explicit context. It reads local records only and never creates one, so it
// does no provider work. A UID that is missing, duplicated or owned by a
// platform workspace is an error.
func FindByUID(contextName, uid string) (*providerpkg.Workspace, error) {
	if uid == "" {
		return nil, fmt.Errorf("%w: empty uid", ErrUIDNotFound)
	}
	all, complete, err := scanLocalWorkspaces(contextName)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	found, err := matchUID(all, uid)
	if err != nil {
		return nil, err
	}
	if found == nil {
		if !complete {
			return nil, ErrScanIncomplete
		}

		return nil, ErrUIDNotFound
	}
	if found.IsPlatform() {
		return nil, ErrPlatformManaged
	}

	return found, nil
}

// matchUID returns the one record with the UID, nil when none has it, and
// ErrUIDAmbiguous when several do.
func matchUID(all []*providerpkg.Workspace, uid string) (*providerpkg.Workspace, error) {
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

	return found, nil
}

// scanLocalWorkspaces lists the persisted records and reports whether every
// listed entry was readable. An entry that cannot be loaded, including one that
// vanished after the listing (a rename or delete mid-scan), makes the scan
// incomplete, so the UID is never reported gone because of a race.
func scanLocalWorkspaces(contextName string) ([]*providerpkg.Workspace, bool, error) {
	dir, err := providerpkg.GetWorkspacesDir(contextName)
	if err != nil {
		return nil, false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	complete := true
	var all []*providerpkg.Workspace
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		ws, lerr := providerpkg.LoadWorkspaceConfig(contextName, entry.Name())
		if lerr != nil {
			complete = false
			continue
		}
		all = append(all, ws)
	}

	return all, complete, nil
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

// UIDResolver reports local workspace records by UID for the gateway. It reads
// local records only.
type UIDResolver struct{}

// Lookup implements gateway.Resolver. Only a complete scan that finds no
// record, or a platform-managed one, counts as gone; any other failure is
// returned so a caller never treats an unreadable record as a deleted one.
func (UIDResolver) Lookup(
	_ context.Context,
	contextName, uid string,
) (gateway.WorkspaceInfo, error) {
	ws, err := FindByUID(contextName, uid)
	if errors.Is(err, ErrUIDNotFound) || errors.Is(err, ErrPlatformManaged) {
		return gateway.WorkspaceInfo{}, gateway.ErrWorkspaceGone
	}
	if err != nil {
		return gateway.WorkspaceInfo{}, err
	}

	return gateway.WorkspaceInfo{ID: ws.ID}, nil
}
