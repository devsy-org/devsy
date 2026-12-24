package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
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
