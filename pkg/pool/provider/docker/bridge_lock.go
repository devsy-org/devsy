package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

const (
	bridgeLockPoll = 20 * time.Millisecond
	bridgeDirMode  = 0o700
)

// callerOwns is a variable so a test can stand in for a directory owned by someone else.
var callerOwns = ownedByCaller

func (p *Provider) lockBridge(ctx context.Context, pool string) (func(), error) {
	if err := checkPool(ctx, pool); err != nil {
		return nil, err
	}
	localUnlock, err := p.bridgeLocks.lock(ctx, pool)
	if err != nil {
		return nil, err
	}
	fileUnlock, err := p.lockBridgeFile(ctx, pool)
	if err != nil {
		localUnlock()
		return nil, err
	}
	return func() {
		fileUnlock()
		localUnlock()
	}, nil
}

func (p *Provider) lockBridgeFile(ctx context.Context, pool string) (func(), error) {
	if err := ensureLockDir(p.lockDir); err != nil {
		return nil, fmt.Errorf("prepare pool bridge lock directory: %w", err)
	}
	path := filepath.Join(p.lockDir, "pool-"+pool+".lock")
	lock := flock.New(path, flock.SetPermissions(0o600))
	if _, err := lock.TryLockContext(ctx, bridgeLockPoll); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("acquire pool bridge lock: %w", err)
	}
	// Keep the path after unlock so another waiter never locks a different inode.
	return func() { _ = lock.Close() }, nil
}

func ensureLockDir(dir string) error {
	if err := os.MkdirAll(dir, bridgeDirMode); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != bridgeDirMode) {
		return errors.New("pool bridge lock directory must be a private directory with mode 0700")
	}
	if !callerOwns(info) {
		return errors.New("pool bridge lock directory must be owned by the current user")
	}
	return nil
}
