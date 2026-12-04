//go:build linux || darwin

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

type manualSweepClock struct {
	base    time.Time
	elapsed atomic.Int64
	waits   chan time.Duration
	tick    chan struct{}
}

func (c *manualSweepClock) Now() time.Time {
	return c.base.Add(time.Duration(c.elapsed.Load()))
}

func (c *manualSweepClock) Wait(ctx context.Context, delay time.Duration) {
	select {
	case <-ctx.Done():
		return
	case c.waits <- delay:
	}
	select {
	case <-ctx.Done():
	case <-c.tick:
		c.elapsed.Add(int64(delay))
	}
}

func TestDaemonRetriesStartupBackoffWhileServing(t *testing.T) {
	f := newFixture(t)
	pending := seedReclaimBackoff(t, f)
	clock := &manualSweepClock{
		base: pending.Updated, waits: make(chan time.Duration), tick: make(chan struct{}, 1),
	}
	f.cfg.sweepClock = clock
	stop, done := f.start(t, 0)
	defer stop()

	require.Equal(t, engine.Backoff(pending.Attempts), receive(t, clock.waits))
	require.Equal(t, 1, countCalls(f, providertest.MethodReclaim))
	require.NotEmpty(t, f.b.Snapshot())
	clock.tick <- struct{}{}

	require.Equal(t, 5*time.Second, receive(t, clock.waits))
	require.Equal(t, 2, countCalls(f, providertest.MethodReclaim))
	require.Empty(t, f.b.Snapshot())
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[pending.ID])
	stop()
	require.NoError(t, receive(t, done))
	require.Equal(t, 2, countCalls(f, providertest.MethodReclaim))
}

func TestDaemonExpiresPersistedQueuedSessionAtOriginalTTL(t *testing.T) {
	f := newFixture(t)
	const ttl = time.Minute
	f.cfg.Pool.Spec.Lifecycle.TTL.Duration = ttl
	queued := seedQueuedForTTL(t, f)
	clock := &manualSweepClock{
		base: queued.Created.Add(ttl - time.Second), waits: make(chan time.Duration),
		tick: make(chan struct{}, 1),
	}
	f.cfg.sweepClock = clock
	stop, done := f.start(t, 0)
	defer stop()

	require.Equal(t, time.Second, receive(t, clock.waits))
	require.Empty(t, f.endReasons(t))
	clock.tick <- struct{}{}
	require.LessOrEqual(t, receive(t, clock.waits), time.Duration(0))
	clock.tick <- struct{}{}
	require.Equal(t, sweepInterval, receive(t, clock.waits))
	require.Equal(t, []string{string(engine.EndTTL)}, f.endReasons(t)[queued.ID])
	require.Zero(t, countCalls(f, providertest.MethodSpawn))
	_, replay := openRun(t, f, runFrame)
	require.Equal(t, session.StateDeleted, nextFrame(t, replay).State)
	require.Equal(t, string(engine.EndTTL), readExit(t, replay).Reason)
	stop()
	require.NoError(t, receive(t, done))
}

func seedQueuedForTTL(t *testing.T, f fixture) session.Session {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	adm, err := store.Admit("work")
	require.NoError(t, err)
	require.Equal(t, session.StateQueued, adm.Session.State)
	return adm.Session
}

func TestEndReplaysLegacyOrphanWhileSweepReclaimsIt(t *testing.T) {
	f := newFixture(t)
	orphan := seedLegacyOrphan(t, f)
	clock := &manualSweepClock{
		base: orphan.Updated, waits: make(chan time.Duration), tick: make(chan struct{}, 1),
	}
	f.cfg.sweepClock = clock
	entered, release := make(chan struct{}), make(chan struct{})
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim && call.Session == orphan.ID {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	stop, done := f.start(t, 0)
	defer func() {
		f.b.SetHook(nil)
		close(release)
		stop()
		require.NoError(t, receive(t, done))
	}()

	require.Equal(t, engine.Backoff(orphan.Attempts), receive(t, clock.waits))
	end := fmt.Sprintf(`{"v":1,"op":"end","session":%q}`, orphan.ID)
	want := socketQuery(t, f, end)
	require.Equal(t, frameExit, want.Type)
	clock.tick <- struct{}{}
	receive(t, entered)
	require.Equal(t, want, socketQuery(t, f, end))
}

func seedLegacyOrphan(t *testing.T, f fixture) session.Session {
	t.Helper()
	id := f.busyRecord(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	_, err = store.Transition(
		id,
		session.StateBusy,
		session.StateReclaiming,
		string(engine.EndInterrupted),
	)
	require.NoError(t, err)
	_, err = store.CountReclaimAttempt(id)
	require.NoError(t, err)
	orphan, err := store.Transition(id, session.StateReclaiming, session.StateOrphaned, "")
	require.NoError(t, err)
	require.Empty(t, orphan.EndReason)
	return orphan
}

func seedReclaimBackoff(t *testing.T, f fixture) session.Session {
	t.Helper()
	id := f.busyRecord(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	writer, err := auditWriter(f.cfg.Pool, f.layout, lock)
	require.NoError(t, err)
	eng, err := engine.New(
		engine.Config{Pool: testPool, Store: store, Audit: writer, Provider: f.b},
	)
	require.NoError(t, err)
	_, err = eng.BeginReclaim(id, engine.EndInterrupted)
	require.NoError(t, err)
	f.b.FailNext(providertest.MethodReclaim, errors.New("retry reclaim"))
	pending, err := eng.Reclaim(t.Context(), id)
	require.ErrorIs(t, err, engine.ErrReclaimIncomplete)
	require.Equal(t, 1, pending.Attempts)
	return pending
}

func TestServingSweepLogsCategoryWithoutErrorDetail(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	t.Cleanup(func() { slog.SetDefault(before) })
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	next := time.Now()
	sweep := servingSweep{
		pass: func(context.Context) (time.Time, error) {
			return next, fmt.Errorf("%w: private-path-canary", engine.ErrAuditFailed)
		},
	}
	require.Equal(t, next, sweep.runPass(t.Context()))
	require.Contains(t, log.String(), `"cause":"audit_write"`)
	require.NotContains(t, log.String(), "private-path-canary")
}

func TestServingSweepRetriesErrorsAndJoinsInFlightPassOnStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		second := make(chan time.Time, 1)
		canceled, finish := make(chan struct{}), make(chan struct{})
		calls := 0
		sweep := servingSweep{
			clock: wallSweepClock{},
			pass: func(ctx context.Context) (time.Time, error) {
				calls++
				if calls == 1 {
					return time.Time{}, errors.New("first sweep failed")
				}
				second <- time.Now()
				<-ctx.Done()
				close(canceled)
				<-finish
				return time.Time{}, ctx.Err()
			},
		}
		stop := sweep.start(t.Context(), start)
		var actual time.Time
		select {
		case actual = <-second:
		case <-time.After(2 * sweepInterval):
			close(finish)
			stop()
			t.Fatal("sweep did not retry after its first pass failed")
		}
		stopped := make(chan struct{})
		go func() {
			stop()
			close(stopped)
		}()
		<-canceled
		synctest.Wait()
		select {
		case <-stopped:
			t.Error("stop returned while a sweep was still in flight")
		default:
		}
		close(finish)
		<-stopped
		require.Equal(t, start.Add(5*time.Second), actual)
		require.Equal(t, 2, calls)
	})
}
