//go:build !windows

package docker

import "github.com/devsy-org/devsy/internal/pool/session"

func takePoolLock(root, pool string) (PoolLock, func(), error) {
	layout, err := session.NewLayout(root, pool)
	if err != nil {
		return nil, nil, err
	}
	l, err := layout.Lock()
	if err != nil {
		return nil, nil, err
	}
	return l, func() { _ = l.Release() }, nil
}
