//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestSocketReplayBeforeOpeningPrompt(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "prompt")
	require.NoError(t, os.WriteFile(path, []byte("prompt"), 0o600))
	req := fmt.Sprintf(
		`{"v":1,"op":"run","request_id":"same","agent":{"argv":["agent"]},"prompt_file":%q}`,
		path,
	)
	stop, result := f.start(t, 0)
	defer stop()
	_, first := openRun(t, f, req)
	closed := readExit(t, first)
	require.NoError(t, os.Remove(path))
	_, repeat := openRun(t, f, req)
	require.True(t, *nextFrame(t, repeat).Existing)
	require.Equal(t, closed, nextFrame(t, repeat))
	missing := fmt.Sprintf(
		`{"v":1,"op":"run","request_id":"new","agent":{"argv":["agent"]},"prompt_file":%q}`,
		path,
	)
	require.Equal(t, "invalid_request", socketQuery(t, f, missing).Code)
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketRecordedTimeoutDuringReclaimRetry(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{TimedOut: true}, nil)
	f.b.FailNext(providertest.MethodReclaim, errors.New("one-shot reclaim failure"))
	stop, result := f.start(t, 0)
	defer stop()
	_, first := openRun(t, f, runFrame)
	closed := readExit(t, first)
	require.Equal(t, float64(124), closed.Code)
	require.Empty(t, closed.State)
	status := fmt.Sprintf(`{"v":1,"op":"status","session":%q}`, closed.Session)
	require.Equal(t, session.StateReclaiming, socketQuery(t, f, status).Record.State)
	_, repeat := openRun(t, f, runFrame)
	require.True(t, *nextFrame(t, repeat).Existing)
	require.Equal(t, closed, nextFrame(t, repeat))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

type failFirstReclaimCount struct {
	engine.Store
	attempted bool
}

func (s *failFirstReclaimCount) CountReclaimAttempt(id string) (session.Session, error) {
	if !s.attempted {
		s.attempted = true
		return session.Session{}, errors.New("reclaim attempt count write failed")
	}
	return s.Store.CountReclaimAttempt(id)
}

func TestSocketRecordedExitAfterReclaimCountError(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{ExitCode: 7}, nil)
	startSocketWithReclaimCountError(t, f)

	_, first := openRun(t, f, runFrame)
	accepted := nextFrame(t, first)
	closed := readExit(t, first)
	require.Equal(t, accepted.Session, closed.Session)
	require.Equal(t, float64(7), closed.Code)
	require.Equal(t, string(engine.EndCompleted), closed.Reason)

	_, repeat := openRun(t, f, runFrame)
	reused := nextFrame(t, repeat)
	require.True(t, *reused.Existing)
	require.Equal(t, session.StateReclaiming, reused.State)
	require.Equal(t, closed, readExit(t, repeat))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
}

func startSocketWithReclaimCountError(t *testing.T, f fixture) {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	writer, err := auditWriter(f.cfg.Pool, f.layout, lock)
	require.NoError(t, err)
	hub := channel.NewHub(nil)
	eng, err := engine.New(engine.Config{
		Pool: testPool, Store: &failFirstReclaimCount{Store: store}, Audit: writer,
		Provider: f.b, Channels: eventChannels{Hub: hub, backend: f.b, writer: writer},
		SpawnSpec: f.cfg.SpawnSpec,
	})
	require.NoError(t, err)
	cfg := runtimeConfig{f.cfg, lock, store, writer, f.layout.SocketPath()}
	ln, err := listen(lock, cfg.socket)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	api := socketAPI{store: store, peerUID: peerUID, runs: cfg.runService(eng, f.b)}
	go func() { done <- accept(ctx, ln, eng, api.handle) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, receive(t, done))
		require.NoError(t, cfg.shutdown(eng, hub))
	})
}

type panicRunner struct{}

func (panicRunner) Run(
	context.Context, request, engine.RunObserver,
) (session.Admission, provider.ExecResult, error) {
	panic("private panic details")
}

func TestExecuteRecoversPanickingRunner(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	store, err := session.OpenStore(
		f.layout.SessionsDir(),
		testPool,
		lock,
		session.Limits{MaxConcurrent: 1},
	)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	svc := runService{run: panicRunner{}, store: store}
	for range 2 {
		var frames []frame
		svc.serveRun(t.Context(), request{
			RequestID: "request", Agent: agentCommand{Argv: []string{testAgent}},
		}, func(f frame) error {
			frames = append(frames, f)
			return nil
		})
		require.Equal(t, []frame{internalFrame()}, frames)
	}
}

type blockedRunner struct {
	active  atomic.Int32
	release chan struct{}
}

func (r *blockedRunner) Run(
	context.Context, request, engine.RunObserver,
) (session.Admission, provider.ExecResult, error) {
	r.active.Add(1)
	defer r.active.Add(-1)
	<-r.release
	return session.Admission{}, provider.ExecResult{}, context.Canceled
}

func TestDisconnectedRunOwnerHoldsConnectionSlotUntilWorkerExits(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.Limits{MaxConcurrent: 1})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	synctest.Test(t, func(t *testing.T) {
		r := &blockedRunner{release: make(chan struct{})}
		defer close(r.release)
		svc := &runService{store: store, run: r}
		slots := make(connectionSlots, maxConnections)
		for i := range maxConnections {
			peer := dispatchRunOwner(t, slots, svc, i)
			synctest.Wait()
			require.NoError(t, peer.Close())
			synctest.Wait()
			require.Len(t, slots, i+1, "canceled owner released its slot before its worker exited")
			require.EqualValues(t, i+1, r.active.Load())
		}

		overflow := dispatchRunOwner(t, slots, svc, maxConnections)
		synctest.Wait()
		_, err := overflow.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)
		require.EqualValues(t, maxConnections, r.active.Load())

		r.release <- struct{}{}
		synctest.Wait()
		require.Len(t, slots, maxConnections-1)
		next := dispatchRunOwner(t, slots, svc, maxConnections+1)
		synctest.Wait()
		require.EqualValues(t, maxConnections, r.active.Load())
		require.NoError(t, next.Close())
	})
}

func dispatchRunOwner(t *testing.T, slots connectionSlots, svc *runService, i int) net.Conn {
	t.Helper()
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	req := request{
		RequestID: fmt.Sprintf("owner-%d", i),
		Agent:     agentCommand{Argv: []string{testAgent}},
	}
	slots.dispatch(
		t.Context(),
		conn,
		nil,
		func(ctx context.Context, conn net.Conn, _ *engine.Engine) {
			svc.serve(ctx, req, wirePeer{input: conn, send: func(frame) error { return nil }})
		},
	)
	return peer
}

type deadlineBackend struct{ Backend }

func (deadlineBackend) Exec(
	ctx context.Context, _, _ string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	if !req.UseContextDeadline {
		return provider.ExecResult{}, errors.New("provider timeout clamp was enabled")
	}
	<-ctx.Done()
	return provider.ExecResult{}, ctx.Err()
}

func TestPoolJobTimeoutIsNotClamped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := engineRunner{backend: deadlineBackend{}, timeout: 2 * time.Hour}
		now := time.Now()
		out, err := r.exec(t.Context(), "workspace", request{})
		require.NoError(t, err)
		require.True(t, out.TimedOut)
		require.Equal(t, 2*time.Hour, time.Since(now))
	})
}

type slowDeadlineBackend struct{ Backend }

func (slowDeadlineBackend) Exec(
	ctx context.Context, _, _ string, _ provider.ExecRequest,
) (provider.ExecResult, error) {
	<-ctx.Done()
	time.Sleep(2 * time.Minute)
	return provider.ExecResult{}, ctx.Err()
}

func TestPoolJobTimeoutKeepsFirstDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		r := engineRunner{backend: slowDeadlineBackend{}, timeout: time.Minute}
		out, err := r.exec(ctx, "workspace", request{})
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
		require.NoError(t, err)
		require.True(t, out.TimedOut)
	})
}

type activeRunInput struct {
	input     *strings.Reader
	requested chan<- struct{}
	closed    <-chan struct{}
}

func (r activeRunInput) Read(b []byte) (int, error) {
	if r.input.Len() > 0 {
		return r.input.Read(b)
	}
	close(r.requested)
	<-r.closed
	return 0, io.EOF
}

func TestRunIgnoresExtraInput(t *testing.T) {
	readExtra := make(chan struct{})
	closed := make(chan struct{})
	input := activeRunInput{strings.NewReader("extra bytes"), readExtra, closed}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go watchDisconnect(input, cancel)
	receive(t, readExtra)
	require.NoError(t, ctx.Err())
	close(closed)
	receive(t, ctx.Done())
}

func TestRunFollowersAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		svc := &runService{}
		for range maxTotalFollowers {
			go svc.followDuplicate(ctx, &history{changed: make(chan struct{})}, func(frame) error {
				return nil
			})
		}
		synctest.Wait()
		got := make(chan frame, 1)
		go svc.followDuplicate(ctx, &history{changed: make(chan struct{})}, func(f frame) error {
			got <- f
			return nil
		})
		synctest.Wait()
		require.Len(t, got, 1)
		require.Equal(t, "pool_full", (<-got).Code)
	})
}

func TestSocketPromotesDurableQueuedKey(t *testing.T) {
	f := newFixture(t)
	id := preadmit(t, f)
	f.b.QueueExec(provider.ExecResult{ExitCode: 7}, nil)
	stop, result := f.start(t, 0)
	defer stop()
	_, frames := openRun(t, f, runFrame)
	accepted := nextFrame(t, frames)
	require.True(t, *accepted.Existing)
	require.Equal(t, session.StateQueued, accepted.State)
	require.Equal(t, id, accepted.Session)
	require.Equal(t, float64(7), readExit(t, frames).Code)
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func preadmit(t *testing.T, f fixture) string {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	defer func() { require.NoError(t, lock.Release()) }()
	st, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	defer func() { require.NoError(t, st.Close()) }()
	adm, err := st.Admit("work")
	require.NoError(t, err)
	require.Equal(t, session.StateQueued, adm.Session.State)
	return adm.Session.ID
}

func TestProviderPanicEndsAndReclaimsRun(t *testing.T) {
	for _, method := range []providertest.Method{
		providertest.MethodSpawn, providertest.MethodStart, providertest.MethodExec,
	} {
		t.Run(string(method), func(t *testing.T) { checkProviderPanic(t, method) })
	}
}

type panicAfterSpawn struct{ Backend }

func (p panicAfterSpawn) Spawn(ctx context.Context, spec provider.Spec) error {
	if err := p.Backend.Spawn(ctx, spec); err != nil {
		return err
	}
	panic("private provider panic value")
}

func checkProviderPanic(t *testing.T, method providertest.Method) {
	t.Helper()
	f := newFixture(t)
	if method == providertest.MethodSpawn {
		f.cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend { return panicAfterSpawn{f.b} }
	} else {
		f.b.SetHook(func(_ context.Context, call providertest.Call) {
			if call.Method == method {
				panic("private provider panic value")
			}
		})
	}
	stop, done := f.start(t, 0)
	defer stop()
	_, frames := openRun(t, f, runFrame)
	admitted := nextFrame(t, frames)
	for {
		got := nextFrame(t, frames)
		if got.terminal() {
			require.Equal(t, internalFrame(), got)
			break
		}
	}
	status := fmt.Sprintf(`{"v":1,"op":"status","session":%q}`, admitted.Session)
	cur := socketQuery(t, f, status).Record
	require.Equal(t, string(engine.EndFailed), cur.EndReason)
	require.Equal(t, session.StateDeleted, cur.State)
	require.Empty(t, f.b.Snapshot())
	require.Equal(t, 1, countCalls(f, providertest.MethodReclaim))
	stop()
	require.NoError(t, receive(t, done))
}

func TestRunFollowerLimitLeavesRoomForOtherRuns(t *testing.T) {
	svc := &runService{}
	first := &history{}
	for range maxRunFollowers {
		release := svc.takeFollower(first)
		require.NotNil(t, release)
		t.Cleanup(release)
	}
	require.Nil(t, svc.takeFollower(first))
	second := &history{}
	release := svc.takeFollower(second)
	require.NotNil(t, release)
	release()
}
