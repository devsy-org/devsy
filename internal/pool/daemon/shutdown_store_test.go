//go:build !windows

package daemon

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestShutdownKeepsFlockWhileSettlementWrites(t *testing.T) {
	checkBlockedSettlement(t, true)
}

func TestShutdownFinishesEndTransitionAfterCutoff(t *testing.T) {
	checkBlockedSettlement(t, false)
}

func checkBlockedSettlement(t *testing.T, afterProvider bool) {
	t.Helper()
	f := newFixture(t)
	reader := installStoreWriteBlock(t)
	defer reader.unblock()
	busy, runDone := make(chan string, 1), make(chan error, 1)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f.cfg.Handle = holdShutdownJob(busy, runDone, release)
	if afterProvider {
		armAfterReclaim(f.b, reader)
	}
	expire, shutdown := handoffGrace(&f)
	defer expire()
	stop, daemonDone := f.start(t, ShutdownGrace)
	f.connect(t)
	id := receive(t, busy)
	if !afterProvider {
		reader.armed.Store(true)
	}
	stop()
	receive(t, shutdown)
	receive(t, reader.entered)
	expire()
	want := session.StateReclaiming
	if afterProvider {
		require.Empty(t, f.b.Snapshot())
		requireDaemonBlockedFor(t, f.layout, daemonDone, 1100*time.Millisecond)
		want = session.StateDeleted
	}
	reader.unblock()
	require.ErrorIs(t, receive(t, daemonDone), context.DeadlineExceeded)
	resume()
	require.ErrorIs(t, receive(t, runDone), engine.ErrShuttingDown)
	require.Equal(t, want, readShutdownRow(t, f, id).State)
}

type storeWriteBlock struct {
	io.Reader
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	unblock func()
}

func installStoreWriteBlock(t *testing.T) *storeWriteBlock {
	t.Helper()
	r := &storeWriteBlock{
		Reader: rand.Reader, entered: make(chan struct{}), release: make(chan struct{}),
	}
	r.unblock = sync.OnceFunc(func() { close(r.release) })
	rand.Reader = r
	t.Cleanup(func() { rand.Reader = r.Reader })
	return r
}

func (r *storeWriteBlock) Read(p []byte) (int, error) {
	// The real Store generates a four-byte temp name after taking Lock.mu.
	if len(p) == 4 && r.armed.CompareAndSwap(true, false) {
		close(r.entered)
		<-r.release
	}
	return r.Reader.Read(p)
}

func armAfterReclaim(b *backend, reader *storeWriteBlock) {
	var reclaimed atomic.Bool
	b.SetHook(func(_ context.Context, call providertest.Call) {
		switch call.Method {
		case providertest.MethodReclaim:
			reclaimed.Store(true)
		case providertest.MethodList:
			if reclaimed.Swap(false) {
				reader.armed.Store(true)
			}
		}
	})
}

func holdShutdownJob(busy chan<- string, done chan<- error, release <-chan struct{}) Handler {
	return func(ctx context.Context, _ net.Conn, eng *engine.Engine) {
		_, err := eng.Run(ctx, "blocked-settlement", func(_ context.Context, id string) error {
			busy <- id
			<-release
			return nil
		})
		done <- err
	}
}

func readShutdownRow(t *testing.T, f fixture, id string) session.Session {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(
		f.layout.SessionsDir(),
		testPool,
		lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity),
	)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	row, err := store.Load(id)
	require.NoError(t, err)
	return row
}
