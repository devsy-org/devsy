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
	goosWindows    = "windows"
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

// linkTrusted is a variable so a test can stand in for a link made by another user.
var linkTrusted = trustedLink

// refuseForeignLinks checks every component, because Lstat on the last one
// follows links in the parents. Links owned by root or the caller are normal
// (the macOS temp directory sits behind one); anyone else's are refused.
func refuseForeignLinks(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for p := abs; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 && !linkTrusted(info) {
			return fmt.Errorf(
				"pool bridge lock path contains a symlink owned by another user: %s",
				p,
			)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

func ensureLockDir(dir string) error {
	if err := os.MkdirAll(dir, bridgeDirMode); err != nil {
		return err
	}
	if err := refuseForeignLinks(dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || (runtime.GOOS != goosWindows && info.Mode().Perm() != bridgeDirMode) {
		return errors.New("pool bridge lock directory must be a private directory with mode 0700")
	}
	if !callerOwns(info) {
		return errors.New("pool bridge lock directory must be owned by the current user")
	}
	return nil
}
