//go:build windows

package docker

import (
	"os"
	"path/filepath"
)

// The session store refuses to run on Windows, so no real lock exists there.
type fakePoolLock struct{ pool, dir string }

func (l fakePoolLock) Pool() string  { return l.pool }
func (l fakePoolLock) Dir() string   { return l.dir }
func (l fakePoolLock) Verify() error { return nil }

func takePoolLock(root, pool string) (PoolLock, func(), error) {
	dir := filepath.Join(root, pool)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	return fakePoolLock{pool: pool, dir: dir}, func() {}, nil
}
