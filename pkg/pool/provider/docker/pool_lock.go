package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const rootIDBytes = 8

// PoolLock proves that this process owns a pool directory. *session.Lock
// satisfies it, and the engine's store holds the same handle.
type PoolLock interface {
	Pool() string
	Dir() string
	Verify() error
}

// WithPoolLock gives the provider the held lock of one pool. Spawn, Start,
// Reclaim, ReleaseShared, Delete and OpenEventsChannel for a pool refuse with
// session.ErrPoolLocked unless the provider holds that pool's lock, so a
// second provider cannot act on a live session. Pass one lock per pool.
func WithPoolLock(l PoolLock) Option {
	return func(p *Provider) { p.poolLocks = append(p.poolLocks, l) }
}

func (p *Provider) lockForPool(pool string) (PoolLock, error) {
	if p.lockSource != nil {
		return p.lockSource(pool)
	}
	for _, l := range p.poolLocks {
		if l != nil && l.Pool() == pool {
			return l, nil
		}
	}
	return nil, nil
}

// checkPoolLocked validates the pool name and requires the pool's lock.
func (p *Provider) checkPoolLocked(ctx context.Context, pool string) error {
	if err := checkPool(ctx, pool); err != nil {
		return err
	}
	_, err := p.poolRoot(pool)
	return err
}

// poolRoot checks the pool lock is held and returns the label value that marks
// objects as belonging to its directory.
func (p *Provider) poolRoot(pool string) (string, error) {
	l, err := p.lockForPool(pool)
	if err != nil {
		return "", errors.Join(session.ErrPoolLocked, err)
	}
	if l == nil {
		return "", fmt.Errorf(
			"%w: the provider holds no lock for pool %q", session.ErrPoolLocked, pool,
		)
	}
	if err := l.Verify(); err != nil {
		return "", errors.Join(session.ErrPoolLocked, err)
	}
	return rootID(l.Dir()), nil
}

// rootID hashes the resolved pool directory so no path text reaches a label.
func rootID(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(sum[:rootIDBytes])
}

// verifyRoot refuses a pool with any container or network that carries another
// root, or none, before the provider creates or adopts anything.
func (p *Provider) verifyRoot(ctx context.Context, pool, root string) error {
	found, err := p.find(ctx, kinds, scope{pool: pool})
	if err != nil {
		return err
	}
	for _, r := range found {
		if got := r.Labels[provider.LabelRoot]; got != root {
			return rootMismatch(pool, root, got)
		}
	}
	return nil
}

func rootMismatch(pool, want, got string) error {
	if got == "" {
		got = "none"
	}
	return fmt.Errorf("%w: pool %q objects carry root %s, this provider's root is %s",
		provider.ErrPoolRoot, pool, got, want)
}
