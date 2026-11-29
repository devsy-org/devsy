//go:build windows

package docker

import "path/filepath"

// The session store refuses to run on Windows, so no real lock exists there.
type fakePoolLock struct{ pool, dir string }

func (l fakePoolLock) Pool() string  { return l.pool }
func (l fakePoolLock) Dir() string   { return l.dir }
func (l fakePoolLock) Verify() error { return nil }

func takePoolLock(root, pool string) (PoolLock, func(), error) {
	return fakePoolLock{pool: pool, dir: filepath.Join(root, pool)}, func() {}, nil
}
