//go:build !windows

package daemon

import (
	"context"
	"net"
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

type cancelAfterSweep struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelAfterSweep) Err() error {
	if c.remaining > 0 {
		c.remaining--
		if c.remaining == 0 {
			c.cancel()
		}
	}
	return c.Context.Err()
}

func (c *cancelAfterSweep) Done() <-chan struct{} {
	if c.remaining == 1 {
		c.cancel()
	}
	return c.Context.Done()
}

type afterReleaseBackend struct {
	Backend
	arm func()
}

func (b afterReleaseBackend) ReleaseShared(ctx context.Context, pool string) error {
	err := b.Backend.ReleaseShared(ctx, pool)
	b.arm()
	return err
}

func TestCanceledAfterStartupSweepDoesNotReplaceSocket(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	require.NoError(t, lock.Release())
	path := f.layout.SocketPath()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	ln.SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())
	before, err := os.Lstat(path)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wrapped := &cancelAfterSweep{Context: ctx, cancel: cancel}
	f.cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend {
		return afterReleaseBackend{f.b, func() {
			// Sweep checks once before serve checks again.
			wrapped.remaining = 2
		}}
	}
	require.ErrorIs(t, Run(wrapped, f.cfg), context.Canceled)
	after, err := os.Lstat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
}
