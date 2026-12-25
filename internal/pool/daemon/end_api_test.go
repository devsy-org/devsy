//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestSocketEndInterruptsActiveSession(t *testing.T) {
	f := newFixture(t)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			<-ctx.Done()
		}
	})
	stop, result := f.start(t, 0)
	defer stop()
	_, frames := openRun(t, f, runFrame)
	accepted := nextFrame(t, frames)
	end := fmt.Sprintf(`{"v":1,"op":"end","session":%q,"reason":"interrupted"}`, accepted.Session)
	closed := socketQuery(t, f, end)
	require.Equal(t, frameExit, closed.Type)
	require.Equal(t, string(engine.EndInterrupted), closed.Reason)
	require.Equal(t, closed, readExit(t, frames))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketRepeatedEndReturnsReclaimingOutcome(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{TimedOut: true}, nil)
	f.b.FailNext(providertest.MethodReclaim, errors.New("one-shot reclaim failure"))
	stop, result := f.start(t, 0)
	defer stop()
	_, frames := openRun(t, f, runFrame)
	closed := readExit(t, frames)
	require.Empty(t, closed.State)
	status := fmt.Sprintf(`{"v":1,"op":"status","session":%q}`, closed.Session)
	require.Equal(t, session.StateReclaiming, socketQuery(t, f, status).Record.State)
	end := fmt.Sprintf(`{"v":1,"op":"end","session":%q}`, closed.Session)
	for range 2 {
		require.Equal(t, closed, socketQuery(t, f, end))
	}
	require.Equal(t, 1, countCalls(f, providertest.MethodReclaim))
	stop()
	require.NoError(t, receive(t, result))
}

func TestEndDoesNotCancelWhenGlobalFollowerLimitIsFull(t *testing.T) {
	svc := &runService{}
	for range maxTotalFollowers {
		release := svc.takeFollower(&history{})
		require.NotNil(t, release)
		t.Cleanup(release)
	}
	job, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &history{changed: make(chan struct{}), cancel: cancel}
	h.add(frame{Type: frameExit})
	var got frame
	svc.endActive(t.Context(), h, func(f frame) error { got = f; return nil })
	require.Equal(t, followerLimitFrame(), got)
	require.NoError(t, job.Err())
}

func TestEndDoesNotCancelWhenRunFollowerLimitIsFull(t *testing.T) {
	svc := &runService{}
	job, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &history{changed: make(chan struct{}), cancel: cancel}
	for range 4 {
		release := svc.takeFollower(h)
		require.NotNil(t, release)
		t.Cleanup(release)
	}
	h.add(frame{Type: frameExit})
	var got frame
	svc.endActive(t.Context(), h, func(f frame) error { got = f; return nil })
	require.Equal(t, followerLimitFrame(), got)
	require.NoError(t, job.Err())
}

func TestSocketEndInterruptsASessionWithoutAnOwner(t *testing.T) {
	f := newFixture(t)
	f.cfg.SpawnSpec = nil
	id := preadmit(t, f)
	stop, result := f.start(t, 0)
	defer stop()
	end := fmt.Sprintf(`{"v":1,"op":"end","session":%q}`, id)

	closed := socketQuery(t, f, end)
	require.Equal(t, frameExit, closed.Type, "%+v", closed)
	require.Equal(t, id, closed.Session)
	require.Equal(t, string(engine.EndInterrupted), closed.Reason)
	require.Equal(t, float64(130), closed.Code)
	require.Equal(t, closed, socketQuery(t, f, end), "a repeat returns the recorded outcome")
	require.Equal(t, 1, countCalls(f, providertest.MethodReclaim))
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[id])
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketEndRefusesAnyReasonButInterrupted(t *testing.T) {
	f := newFixture(t)
	id := preadmit(t, f)
	stop, result := f.start(t, 0)
	defer stop()
	end := fmt.Sprintf(`{"v":1,"op":"end","session":%q,"reason":"failed"}`, id)

	refused := socketQuery(t, f, end)
	require.Equal(t, frameError, refused.Type)
	require.Equal(t, "invalid_request", refused.Code)
	require.Zero(t, countCalls(f, providertest.MethodReclaim))
	status := fmt.Sprintf(`{"v":1,"op":"status","session":%q}`, id)
	require.Equal(t, session.StateQueued, socketQuery(t, f, status).Record.State)
	stop()
	require.NoError(t, receive(t, result))
}

type endedDuringStartRunner struct{ store *session.Store }

func (r endedDuringStartRunner) Run(
	_ context.Context, req request, observe engine.RunObserver,
) (session.Admission, provider.ExecResult, error) {
	adm, err := r.store.Admit(req.RequestID)
	if err != nil {
		return adm, provider.ExecResult{}, err
	}
	observe(adm, true)
	live, ok, err := r.store.Promote()
	if err != nil || !ok {
		return adm, provider.ExecResult{}, errors.Join(err, errors.New("not promoted"))
	}
	for _, to := range []session.State{session.StateReady, session.StateBusy} {
		if live, err = r.store.Transition(live.ID, live.State, to, ""); err != nil {
			return adm, provider.ExecResult{}, err
		}
	}
	adm.Session = live
	// An end request wins the engine lock and records the outcome first.
	if _, err = r.store.RecordEnd(live.ID, string(engine.EndInterrupted)); err != nil {
		return adm, provider.ExecResult{}, err
	}
	_, err = r.store.Transition(
		live.ID, session.StateBusy, session.StateReclaiming, string(engine.EndInterrupted),
	)
	return adm, provider.ExecResult{}, errors.Join(err, engine.ErrNotEndable)
}

func TestRunReportsTheRecordedExitWhenEndWonTheRace(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.LimitsFrom(f.cfg.Pool.Spec.Capacity))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	svc := &runService{store: store, run: endedDuringStartRunner{store: store}}

	var frames []frame
	svc.serveRun(t.Context(), request{
		RequestID: "raced", Agent: agentCommand{Argv: []string{testAgent}},
	}, func(f frame) error {
		frames = append(frames, f)
		return nil
	})
	last := frames[len(frames)-1]
	require.Equal(t, frameExit, last.Type, "%+v", frames)
	require.Equal(t, string(engine.EndInterrupted), last.Reason)
	require.Equal(t, 130, last.Code)
}
