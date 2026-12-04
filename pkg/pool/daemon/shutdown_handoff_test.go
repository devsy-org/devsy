//go:build !windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

type shutdownLockBackend struct {
	*backend
	lock     *session.Lock
	attempts chan error
}

func (b *shutdownLockBackend) Reclaim(ctx context.Context, pool, id string) error {
	err := b.lock.Verify()
	b.attempts <- err
	if err != nil {
		return errors.Join(provider.ErrOwnershipUnverified, err)
	}
	return b.backend.Reclaim(ctx, pool, id)
}

func TestExpiredHandoffKeepsPoolLockDuringListOutage(t *testing.T) {
	f := newFixture(t)
	f.cfg.Pool.Spec.Lifecycle.TTL.Duration = time.Second
	attempts := make(chan error, 4)
	f.cfg.NewBackend = func(lock *session.Lock, _ *channel.Hub) Backend {
		return &shutdownLockBackend{backend: f.b, lock: lock, attempts: attempts}
	}
	expired := make(chan error, 1)
	runDone := make(chan error, 1)
	release := make(chan struct{})
	releaseJob := sync.OnceFunc(func() { close(release) })
	defer releaseJob()
	f.cfg.Handle = expiredHandoffHandler(expired, runDone, release)
	const grace = 5 * time.Second
	stop, daemonDone := f.start(t, grace)
	_ = f.connect(t)
	require.EqualError(t, receive(t, expired), "pool session TTL expired")
	require.Len(t, f.b.Snapshot(), 3)
	bad := filepath.Join(f.layout.SessionsDir(), "unexpected")
	require.NoError(t, os.WriteFile(bad, []byte("fixture"), 0o600))
	start := time.Now()
	stop()
	var daemonErr error
	var early bool
	select {
	case daemonErr = <-daemonDone:
		early = true
	case <-time.After(100 * time.Millisecond):
	}
	releaseJob()
	runErr := receive(t, runDone)
	if !early {
		daemonErr = receive(t, daemonDone)
	}
	require.ErrorContains(t, daemonErr, "unexpected")
	lockErr := receive(t, attempts)
	require.Empty(
		t, f.b.Snapshot(),
		"daemon returned early=%t; elapsed=%s of %s; lock check=%v; run=%v",
		early, time.Since(start), grace, lockErr, runErr,
	)
	require.False(t, early)
	require.NoError(t, lockErr)
	require.NoError(t, runErr)
	ends := f.endReasons(t)
	require.Len(t, ends, 1)
	for _, reasons := range ends {
		require.Equal(t, []string{string(engine.EndCompleted)}, reasons)
	}
}

func expiredHandoffHandler(expired, runDone chan<- error, release <-chan struct{}) Handler {
	return func(ctx context.Context, _ net.Conn, eng *engine.Engine) {
		job := func(job context.Context, _ string) (engine.JobResult, error) {
			<-job.Done()
			expired <- context.Cause(job)
			<-release
			code := 7
			return engine.JobResult{ExitCode: &code}, nil
		}
		_, err := eng.RunWithResult(ctx, "expired-handoff", job)
		runDone <- err
	}
}
