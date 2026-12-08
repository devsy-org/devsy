package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
)

const hookTimeout = 10 * time.Second

// OpenIfConfigured opens the gateway store only when a policy was ever
// written, and returns nil otherwise. It never creates the directory, so
// deleting a workspace or completing a command on a host that does not use the
// gateway leaves no trace.
func OpenIfConfigured() (*Store, error) {
	dir, err := config.DefaultPathManager().GatewayDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, policyFileName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil //nolint:nilnil // no gateway configured is a normal answer
		}

		return nil, err
	}

	return Open(dir)
}

// RevokeForWorkspace revokes every grant of a deleted workspace, by UID. The
// worker also drops these grants on its next reconcile, so a failure here
// only delays revocation by one interval.
func RevokeForWorkspace(ctx context.Context, contextName, uid string) error {
	return revokeExisting(ctx, Mutation{
		Kind: MutRevokeWorkspace, Context: contextName, WorkspaceUID: uid,
	})
}

// RevokeForWorkspaceID revokes the grants of a deleted workspace by its ID, for
// a delete that could not read the record and so has no UID.
func RevokeForWorkspaceID(ctx context.Context, contextName, workspaceID string) error {
	return revokeExisting(ctx, Mutation{
		Kind: MutRevokeID, Context: contextName, WorkspaceID: workspaceID,
	})
}

// RevokeForContext revokes every grant of a deleted context.
func RevokeForContext(ctx context.Context, contextName string) error {
	return revokeExisting(ctx, Mutation{Kind: MutRevokeContext, Context: contextName})
}

func revokeExisting(ctx context.Context, m Mutation) error {
	store, err := OpenIfConfigured()
	if err != nil || store == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	_, err = (&Controller{Store: store}).Mutate(ctx, m)

	return err
}
