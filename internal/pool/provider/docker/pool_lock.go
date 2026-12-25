package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const rootIDBytes = 8

// PoolLock proves that this process owns a pool directory. *session.Lock
// satisfies it, and the engine's store holds the same handle.
type PoolLock interface {
	Pool() string
	Dir() string
	Verify() error
}

// WithPoolLock gives the provider the held lock of one pool. Spawn, Start, Exec,
// Reclaim, ReleaseShared, Delete and OpenEventsChannel for a pool refuse with
// session.ErrPoolLocked unless the provider holds that pool's lock, so a
// second provider cannot act on a live session. Pass one lock per pool; if a
// pool name appears twice, the first lock for it is used.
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
	id, err := rootID(l.Dir())
	if err != nil {
		return "", errors.Join(session.ErrPoolLocked, err)
	}
	return id, nil
}

// rootID hashes the resolved pool directory so no path text reaches a label.
func rootID(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve pool directory: %w", err)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(resolved)))
	return hex.EncodeToString(sum[:rootIDBytes]), nil
}

var rootLabelPattern = regexp.MustCompile("^[0-9a-f]{16}$")

// foreignRoot reports a root label that is set and is not this provider's.
// Objects without one come from an older build and stay reclaimable.
func foreignRoot(r provider.Resource, root string) bool {
	got := r.Labels[provider.LabelRoot]
	return got != "" && got != root
}

// visibleRoot returns the root a pool-scoped lookup must stay inside. A
// provider with no lock for the pool gets the raw view, as List always has.
func (p *Provider) visibleRoot(pool string) (string, bool, error) {
	if l, _ := p.lockForPool(pool); l == nil {
		return "", false, nil
	}
	root, err := p.poolRoot(pool)
	return root, err == nil, err
}

// unverified marks an error that ended Reclaim before it checked ownership.
func unverified(err error) error {
	return errors.Join(provider.ErrOwnershipUnverified, err)
}

func (p *Provider) refuseForeignObject(pool string, r provider.Resource) error {
	root, err := p.poolRoot(pool)
	if err != nil {
		return err
	}
	if foreignRoot(r, root) {
		return rootMismatch(pool, root, r.Labels[provider.LabelRoot])
	}
	return nil
}

// refuseOtherRoot refuses to act on a session whose objects carry another root.
func (p *Provider) refuseOtherRoot(ctx context.Context, s scope) error {
	root, err := p.poolRoot(s.pool)
	if err != nil {
		return err
	}
	found, err := p.findAll(ctx, kinds, s)
	if err != nil {
		return unverified(err)
	}
	for _, r := range found {
		if foreignRoot(r, root) {
			return rootMismatch(s.pool, root, r.Labels[provider.LabelRoot])
		}
	}
	return nil
}

// verifyRoot refuses a pool with any container or network that carries another
// root, or none, before the provider creates or adopts anything.
func (p *Provider) verifyRoot(ctx context.Context, pool, root string) error {
	found, err := p.findAll(ctx, kinds, scope{pool: pool})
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
	switch {
	case got == "":
		got = "none"
	case !rootLabelPattern.MatchString(got):
		got = "invalid"
	}
	return fmt.Errorf("%w: pool %q objects carry root %s, this provider's root is %s",
		provider.ErrPoolRoot, pool, got, want)
}
