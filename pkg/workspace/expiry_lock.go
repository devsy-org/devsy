package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
)

const expiryLockPoll = 100 * time.Millisecond

func lockExpiry(ctx context.Context, contextName, workspaceID string) (func(), error) {
	path, err := clientimplementation.WorkspaceLockPath(contextName, workspaceID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create workspace locks dir: %w", err)
	}
	lock := flock.New(path + ".expiry")
	if _, err := lock.TryLockContext(ctx, expiryLockPoll); err != nil {
		return nil, fmt.Errorf("lock workspace expiry: %w", err)
	}
	return func() { _ = lock.Unlock() }, nil
}

type GuardedQuiesce struct {
	Context     string
	WorkspaceID string
	StillWanted func() error
	Quiesce     func(context.Context, string) error
}

func (g GuardedQuiesce) Run(ctx context.Context) error {
	if g.StillWanted == nil {
		return g.Quiesce(ctx, g.WorkspaceID)
	}
	unlock, err := lockExpiry(ctx, g.Context, g.WorkspaceID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := g.StillWanted(); err != nil {
		return err
	}
	return g.Quiesce(ctx, g.WorkspaceID)
}

func StartInProgress(contextName, workspaceID string) bool {
	path, err := clientimplementation.WorkspaceLockPath(contextName, workspaceID)
	if err != nil {
		return false
	}
	if _, err := os.Stat(path); err != nil {
		return false
	}
	lock := flock.New(path)
	locked, err := lock.TryLock()
	if err != nil {
		return false
	}
	if !locked {
		return true
	}
	_ = lock.Unlock()
	return false
}

func RemovePassedExpiry(ctx context.Context, workspaceClient client.BaseWorkspaceClient) {
	workspace := workspaceClient.WorkspaceConfig()
	if workspace == nil || workspace.ExpiresAt == nil {
		return
	}
	removed, err := removePassedExpiry(ctx, workspace, time.Now())
	if err != nil {
		log.Warnf("remove the passed expiry of workspace %s: %v", workspace.ID, err)
		return
	}
	if setter, ok := workspaceClient.(expirySetter); ok && removed {
		setter.SetExpiry(nil, "")
	}
}

func removePassedExpiry(
	ctx context.Context,
	workspace *providerpkg.Workspace,
	now time.Time,
) (bool, error) {
	unlock, err := lockExpiry(ctx, workspace.Context, workspace.ID)
	if err != nil {
		return false, err
	}
	defer unlock()
	current, loadErr := providerpkg.LoadWorkspaceConfig(workspace.Context, workspace.ID)
	if loadErr != nil || current.UID != workspace.UID || !Expired(current, now) {
		return false, nil
	}
	if _, err := applyExpiry(current, ExpiryRequest{}, now); err != nil {
		return false, err
	}
	if err := providerpkg.SaveWorkspaceConfig(current); err != nil {
		return false, fmt.Errorf("save workspace expiry: %w", err)
	}
	return true, nil
}
