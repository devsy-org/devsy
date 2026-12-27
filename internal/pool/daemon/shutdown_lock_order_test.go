//go:build !windows

package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestDaemonWaitsForInFlightRunProviderWork(t *testing.T) {
	methods := []providertest.Method{
		providertest.MethodSpawn, providertest.MethodStart, providertest.MethodReclaim,
	}
	for _, method := range methods {
		t.Run(string(method), func(t *testing.T) { checkInFlightRun(t, method, false) })
	}
	t.Run("canceled startup reclaim", func(t *testing.T) {
		checkInFlightRun(t, providertest.MethodReclaim, true)
	})
}

func checkInFlightRun(t *testing.T, method providertest.Method, abortStart bool) {
	t.Helper()
	f := newFixture(t)
	runCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runDone := make(chan error, 1)
	f.cfg.Handle = func(_ context.Context, _ net.Conn, eng *engine.Engine) {
		_, err := eng.Run(runCtx, "blocked-provider", func(context.Context, string) error {
			return nil
		})
		runDone <- err
	}
	entered, release := make(chan context.Context, 1), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f.b.SetHook(blockRunProvider(method, entered, release, func() {
		if abortStart {
			cancel()
		}
	}))
	expire, shutdown := handoffGrace(&f)
	defer expire()
	stop, daemonDone := f.start(t, ShutdownGrace)
	f.connect(t)
	providerCtx := receive(t, entered)
	stop()
	receive(t, shutdown)
	expire()
	requireDaemonBlockedFor(t, f.layout, daemonDone, 125*time.Millisecond)
	require.NoError(t, providerCtx.Err())
	cancel()
	resume()
	require.ErrorIs(t, receive(t, daemonDone), context.DeadlineExceeded)
	if method == providertest.MethodReclaim && !abortStart {
		require.NoError(t, receive(t, runDone))
	} else {
		require.ErrorIs(t, receive(t, runDone), context.Canceled)
	}
	if method == providertest.MethodSpawn {
		for _, call := range f.b.Calls() {
			require.NotEqual(t, providertest.MethodStart, call.Method)
		}
	}
	requirePoolFlock(t, f.layout, false)
}

func blockRunProvider(
	method providertest.Method,
	entered chan<- context.Context,
	release <-chan struct{},
	start func(),
) func(context.Context, providertest.Call) {
	var first sync.Once
	return func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodStart {
			start()
		}
		if call.Method == method {
			first.Do(func() {
				entered <- ctx
				<-release
			})
		}
	}
}

func handoffGrace(f *fixture) (context.CancelFunc, <-chan struct{}) {
	grace, expire := context.WithCancel(context.Background())
	started := make(chan struct{})
	f.cfg.shutdownContext = func() (context.Context, context.CancelFunc) {
		close(started)
		return manualShutdownDeadline{grace}, expire
	}
	return expire, started
}

func requireDaemonBlockedFor(
	t *testing.T,
	layout session.Layout,
	done <-chan error,
	delay time.Duration,
) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("daemon returned before in-flight work exited: %v", err)
	case <-time.After(delay):
	}
	requirePoolFlock(t, layout, true)
}

func requirePoolFlock(t *testing.T, layout session.Layout, held bool) {
	t.Helper()
	lock, err := layout.Lock()
	if err == nil {
		require.NoError(t, lock.Release())
	}
	if held {
		require.ErrorIs(t, err, session.ErrPoolLocked)
	} else {
		require.NoError(t, err)
	}
}

func TestExpiredOwnerDoesNotReclaimAfterDaemonStops(t *testing.T) {
	for _, fault := range []string{"list outage", "missing row", "terminal write"} {
		t.Run(fault, func(t *testing.T) { checkLateOwner(t, fault) })
	}
}

const lateOwnerTTL = 3 * time.Second

func receiveExpiry(t *testing.T, expired <-chan error) error {
	t.Helper()
	select {
	case err := <-expired:
		return err
	case <-time.After(lateOwnerTTL + testWait):
		t.Fatal("job did not start before its TTL, or never expired")
		return nil
	}
}

func checkLateOwner(t *testing.T, fault string) {
	t.Helper()
	f := newFixture(t)
	if fault == "terminal write" {
		installCollidingTempNames(t)
	}
	f.cfg.Pool.Spec.Lifecycle.TTL.Duration = lateOwnerTTL
	attempts := make(chan error, 4)
	f.cfg.NewBackend = func(lock *session.Lock, _ *channel.Hub) Backend {
		return &shutdownLockBackend{backend: f.b, lock: lock, attempts: attempts}
	}
	expired, runDone := make(chan error, 1), make(chan error, 1)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	f.cfg.Handle = expiredHandoffHandler(expired, runDone, release)
	expire, shutdown := handoffGrace(&f)
	defer expire()
	stop, daemonDone := f.start(t, ShutdownGrace)
	f.connect(t)
	require.EqualError(t, receiveExpiry(t, expired), "pool session TTL expired")
	wantErr := breakOwnerInventory(t, f, fault)
	stop()
	receive(t, shutdown)
	daemonErr := shutdownWithoutOwner(t, daemonDone, expire)
	if wantErr == "" {
		require.NoError(t, daemonErr)
	} else {
		require.ErrorContains(t, daemonErr, wantErr)
	}
	requirePoolFlock(t, f.layout, false)
	resume()
	runErr := receive(t, runDone)
	require.Empty(t, attempts, "late provider entry after flock release; run: %v", runErr)
	require.ErrorIs(t, runErr, engine.ErrShuttingDown)
	require.Len(t, f.b.Snapshot(), 3)
}

func shutdownWithoutOwner(t *testing.T, done <-chan error, expire func()) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(250 * time.Millisecond):
		t.Error("daemon waited for the job despite unavailable inventory")
		expire()
		return receive(t, done)
	}
}

func breakOwnerInventory(t *testing.T, f fixture, fault string) string {
	t.Helper()
	resources := f.b.Snapshot()
	require.Len(t, resources, 3)
	dir := f.layout.SessionsDir()
	switch fault {
	case "list outage":
		require.NoError(t, os.WriteFile(filepath.Join(dir, "unexpected"), []byte("fixture"), 0o600))
		return "unexpected"
	case "missing row":
		id := resources[0].Labels[provider.LabelSession]
		require.NoError(
			t,
			os.Rename(filepath.Join(dir, id+".json"), filepath.Join(f.cfg.Root, "held-row.json")),
		)
		return ""
	default:
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".tmp-0"), nil, 0o600))
		return "create record temp file: file already exists"
	}
}

type collidingTempNames struct{ io.Reader }

func (r collidingTempNames) Read(p []byte) (int, error) {
	if len(p) == 4 {
		clear(p)
		return len(p), nil
	}
	return r.Reader.Read(p)
}

func installCollidingTempNames(t *testing.T) {
	t.Helper()
	original := rand.Reader
	rand.Reader = collidingTempNames{original}
	t.Cleanup(func() { rand.Reader = original })
}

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
