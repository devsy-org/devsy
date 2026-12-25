//go:build !windows

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

const (
	testPool  = "agents"
	testImage = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
	testWait  = 4 * time.Second
)

type backend struct {
	providertest.Fake
	root string

	mu     sync.Mutex
	events []string
}

func (b *backend) OpenEventsChannel(
	hub *channel.Hub, _, id string, sink channel.Sink,
) (*channel.Channel, error) {
	b.record("open:" + id)
	return hub.Open(id, filepath.Join(b.root, id+".sock"), sink, channel.WithOnClosed(func() {
		for _, res := range b.Snapshot() {
			if res.Labels[provider.LabelSession] == id {
				b.record("close with resource:" + id)
				return
			}
		}
		b.record("close:" + id)
	}))
}

func (b *backend) Reclaim(ctx context.Context, pool, id string) error {
	err := b.Fake.Reclaim(ctx, pool, id)
	b.record("reclaim:" + id)
	return err
}

func (b *backend) record(event string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, event)
}

func (b *backend) log() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.events...)
}

type fixture struct {
	cfg    Config
	layout session.Layout
	b      *backend
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "pool-up-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	layout, err := session.NewLayout(root, testPool)
	require.NoError(t, err)
	p := &poolconfig.Pool{Metadata: poolconfig.Metadata{Name: testPool}, Spec: poolconfig.Spec{
		Provider: poolconfig.Provider{Name: "docker"},
		Capacity: poolconfig.Capacity{MaxConcurrent: 2, MaxQueued: 2},
	}}
	p.ApplyDefaults()
	b := &backend{root: root}
	cfg := Config{Pool: p, Root: root, SpawnSpec: func(session.Session) provider.Spec {
		return provider.Spec{Image: testImage, Egress: &provider.EgressSpec{Image: testImage}}
	}}
	cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend { return b }
	return fixture{cfg: cfg, layout: layout, b: b}
}

func (f fixture) start(t *testing.T, grace time.Duration) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	exited := make(chan struct{})
	f.cfg.grace = grace
	go func() {
		defer close(exited)
		result <- Run(ctx, f.cfg)
	}()
	// Runs before the fixture removes its root, so the daemon cannot still be
	// writing into it.
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(testWait):
			t.Error("daemon did not exit before cleanup")
		}
	})
	return cancel, result
}

func (f fixture) connect(t *testing.T) net.Conn {
	t.Helper()
	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = (&net.Dialer{}).DialContext(t.Context(), "unix", f.layout.SocketPath())
		return err == nil
	}, testWait, 5*time.Millisecond)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(testWait):
		t.Fatal("timed out waiting for daemon")
		var zero T
		return zero
	}
}

func TestPoolLockAndSocket(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: f.layout.SocketPath(), Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())
	require.NoError(t, lock.Release())

	stop, result := f.start(t, ShutdownGrace)
	conn := f.connect(t)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(testWait)))
	_, err = io.WriteString(conn, pingJSON+"\n"+pingJSON+"\n")
	require.NoError(t, err)
	reply, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.Equal(t, 1, bytes.Count(reply, []byte("\n")))
	require.True(t, bytes.HasSuffix(reply, []byte("\n")))
	requireMode(t, f.layout.SocketPath(), 0o600)
	requireMode(t, f.layout.Dir(), 0o700)
	calls := f.b.Calls()
	require.NotEmpty(t, calls)
	second := f.cfg
	second.NewBackend = func(*session.Lock, *channel.Hub) Backend {
		t.Error("second process constructed a provider")
		return f.b
	}
	require.ErrorIs(t, Run(t.Context(), second), session.ErrPoolLocked)
	require.Equal(t, calls, f.b.Calls())
	requireMode(t, f.layout.SocketPath(), 0o600)
	stop()
	require.NoError(t, receive(t, result))
	require.NoFileExists(t, f.layout.SocketPath())
	lock, err = f.layout.Lock()
	require.NoError(t, err)
	require.NoError(t, lock.Release())
}

func requireMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.Equal(t, mode, info.Mode().Perm())
}

func (f fixture) busyRecord(t *testing.T) string {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	_, err = store.Admit("abandoned")
	require.NoError(t, err)
	s, ok, err := store.Promote()
	require.NoError(t, err)
	require.True(t, ok)
	_, err = store.Transition(s.ID, session.StateSpawning, session.StateReady, "")
	require.NoError(t, err)
	_, err = store.Transition(s.ID, session.StateReady, session.StateBusy, "")
	require.NoError(t, err)
	f.addSidecar(s.ID)
	return s.ID
}

func (f fixture) addSidecar(id string) {
	f.b.Add(provider.Resource{Kind: provider.RoleSidecar, Name: id, Labels: map[string]string{
		provider.LabelPool: testPool, provider.LabelSession: id,
	}})
}

func TestReconcileBeforeFirstChannel(t *testing.T) {
	f := newFixture(t)
	busy := f.busyRecord(t)
	orphan, err := session.NewID(testPool)
	require.NoError(t, err)
	f.addSidecar(orphan)
	f.b.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method != providertest.MethodReclaim {
			return
		}
		if call.Session == busy {
			if reasons := f.endReasons(t)[busy]; len(reasons) != 1 ||
				reasons[0] != string(engine.EndPoolRestart) {
				t.Errorf("busy session has no durable restart end: %v", reasons)
			}
		}
		if _, err := os.Lstat(
			f.layout.SocketPath(),
		); (call.Session == busy || call.Session == orphan) &&
			!os.IsNotExist(err) {
			t.Errorf("socket visible during restart reclaim: %v", err)
		}
	})
	type outcome struct {
		id  string
		err error
	}
	ran := make(chan outcome, 1)
	f.cfg.Handle = func(ctx context.Context, conn net.Conn, eng *engine.Engine) {
		defer func() { _ = conn.Close() }()
		a, err := eng.Run(ctx, "new work", func(context.Context, string) error { return nil })
		ran <- outcome{a.Session.ID, err}
	}
	stop, result := f.start(t, ShutdownGrace)
	f.connect(t)
	out := receive(t, ran)
	require.NoError(t, out.err)
	require.Equal(t, []string{
		"reclaim:" + orphan, "reclaim:" + busy, "open:" + out.id,
		"reclaim:" + out.id, "close:" + out.id,
	}, f.b.log())
	require.Empty(t, f.b.Snapshot())
	stop()
	require.NoError(t, receive(t, result))
	require.Equal(t, map[string][]string{
		busy: {string(engine.EndPoolRestart)}, out.id: {string(engine.EndCompleted)},
	}, f.endReasons(t))
}

func (f fixture) endReasons(t *testing.T) map[string][]string {
	t.Helper()
	reader, err := audit.OpenReader(f.layout.AuditDir())
	require.NoError(t, err)
	reasons := map[string][]string{}
	err = reader.Scan(audit.ReaderFilter{}, func(line []byte) error {
		var rec struct {
			Type, Session string
			Data          map[string]json.RawMessage
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		if rec.Type != envelope.AuditSessionEnd {
			return nil
		}
		var reason string
		if err := json.Unmarshal(rec.Data[attrkey.SessionEndReason], &reason); err != nil {
			return err
		}
		reasons[rec.Session] = append(reasons[rec.Session], reason)
		return nil
	}, func(err error) { t.Error(err) })
	require.NoError(t, err)
	return reasons
}

func TestShutdownReclaimsBeforeClosing(t *testing.T) {
	f := newFixture(t)
	started, release, finished := make(chan string, 2), make(chan struct{}), make(chan error, 2)
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	f.cfg.Handle = func(ctx context.Context, conn net.Conn, eng *engine.Engine) {
		defer func() { _ = conn.Close() }()
		_, err := eng.Run(ctx, readKey(conn), func(_ context.Context, id string) error {
			started <- id
			<-release
			return nil
		})
		finished <- err
	}
	stop, result := f.start(t, ShutdownGrace)
	for _, key := range []string{"a", "b"} {
		_, err := io.WriteString(f.connect(t), key)
		require.NoError(t, err)
	}
	first, second := receive(t, started), receive(t, started)
	stop()
	require.NoError(t, receive(t, result))
	unblock()
	require.ErrorIs(t, receive(t, finished), context.Canceled)
	require.ErrorIs(t, receive(t, finished), context.Canceled)
	require.Empty(t, f.b.Snapshot())
	log := f.b.log()
	require.Len(t, log, 6)
	for _, id := range []string{first, second} {
		require.Contains(t, log, "open:"+id)
		require.Contains(t, log, "reclaim:"+id)
		require.Contains(t, log, "close:"+id)
	}
	require.Equal(t, map[string][]string{
		first: {string(engine.EndInterrupted)}, second: {string(engine.EndInterrupted)},
	}, f.endReasons(t))
}

func readKey(conn net.Conn) string {
	var key [1]byte
	_, _ = io.ReadFull(conn, key[:])
	return string(key[:])
}

type manualShutdownDeadline struct{ context.Context }

func (d manualShutdownDeadline) Err() error {
	if d.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

func TestShutdownDeadlineKeepsLockUntilReclaimReturns(t *testing.T) {
	f := newFixture(t)
	deadline, expire := context.WithCancel(context.Background())
	defer expire()
	f.cfg.shutdownContext = func() (context.Context, context.CancelFunc) {
		return manualShutdownDeadline{deadline}, expire
	}
	entered, hold, expired := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(hold) })
	defer unblock()
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			close(entered)
			<-ctx.Done()
			close(expired)
			<-hold
		}
	})
	stop, result, _ := f.startActive(t, 0)
	stop()
	receive(t, entered)
	expire()
	receive(t, expired)
	lock, err := f.layout.Lock()
	if err == nil {
		_ = lock.Release()
	}
	require.ErrorIs(t, err, session.ErrPoolLocked)
	require.NoFileExists(t, f.layout.SocketPath())
	unblock()
	require.ErrorIs(t, receive(t, result), context.DeadlineExceeded)
	lock, err = f.layout.Lock()
	require.NoError(t, err)
	require.NoError(t, lock.Release())
}

func (f fixture) startActive(
	t *testing.T,
	grace time.Duration,
) (context.CancelFunc, <-chan error, string) {
	t.Helper()
	hubs := make(chan *channel.Hub, 1)
	f.cfg.NewBackend = func(_ *session.Lock, hub *channel.Hub) Backend {
		hubs <- hub
		return f.b
	}
	started := make(chan string, 1)
	f.cfg.Handle = func(ctx context.Context, conn net.Conn, eng *engine.Engine) {
		defer func() { _ = conn.Close() }()
		_, _ = eng.Run(ctx, "live", func(ctx context.Context, id string) error {
			started <- id
			<-ctx.Done()
			return ctx.Err()
		})
	}
	stop, result := f.start(t, grace)
	f.connect(t)
	id, hub := receive(t, started), receive(t, hubs)
	t.Cleanup(func() {
		f.b.SetHook(nil)
		f.b.SetError(providertest.MethodReclaim, nil)
		_ = f.b.Fake.Reclaim(context.Background(), testPool, id)
		_ = hub.Close()
	})
	return stop, result, id
}

func TestShutdownRetriesBeforeClosingChannel(t *testing.T) {
	f := newFixture(t)
	f.b.FailNext(providertest.MethodReclaim, errors.New("try again"))
	stop, result, id := f.startActive(t, ShutdownGrace)
	stop()
	require.NoError(t, receive(t, result))
	require.Equal(
		t,
		[]string{"open:" + id, "reclaim:" + id, "reclaim:" + id, "close:" + id},
		f.b.log(),
	)
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[id])
}

func TestShutdownLeavesUnreclaimedChannelOpen(t *testing.T) {
	f := newFixture(t)
	f.b.SetError(providertest.MethodReclaim, errors.New("still running"))
	stop, result, id := f.startActive(t, ShutdownGrace)
	stop()
	err := receive(t, result)
	require.NotContains(t, f.b.log(), "close with resource:"+id)
	require.ErrorIs(t, err, engine.ErrReclaimIncomplete)
	require.NotEmpty(t, f.b.Snapshot())
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[id])
}
