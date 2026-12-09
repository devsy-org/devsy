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
	dir, err := config.GatewayDir(config.DefaultPathManager())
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

// RevokeGoneForContext revokes the grants of every workspace in the context
// that the resolver reports gone, for a delete that could not read the record
// and so has no UID. The workspace ID cached in a grant goes stale when the
// workspace is renamed while the gateway is stopped, so matching by the deleted
// name could miss the grants. Every UID with a live grant or an access record
// is checked instead, so a record left behind by revoked grants is cleaned up
// too. A UID is
// revoked only when the resolver reports it gone. One that still exists, or
// whose lookup failed, is left to the worker's reconcile.
func RevokeGoneForContext(ctx context.Context, resolver Resolver, contextName string) error {
	store, err := OpenIfConfigured()
	if err != nil || store == nil {
		return err
	}
	p, err := store.Load()
	if errors.Is(err, ErrNoPolicy) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, uid := range p.CleanupUIDs(contextName) {
		if _, lerr := resolver.Lookup(ctx, contextName, uid); !errors.Is(lerr, ErrWorkspaceGone) {
			continue
		}
		errs = append(errs, RevokeForWorkspace(ctx, contextName, uid))
	}

	return errors.Join(errs...)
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
