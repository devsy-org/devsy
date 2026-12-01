//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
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
