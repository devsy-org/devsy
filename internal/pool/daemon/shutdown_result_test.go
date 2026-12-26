//go:build !windows

package daemon

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/stretchr/testify/require"
)

func TestShutdownSendsTheRunningJobItsResult(t *testing.T) {
	f := newFixture(t)
	started := make(chan struct{}, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			started <- struct{}{}
			<-ctx.Done()
		}
	})
	stop, result := f.start(t, 0)
	_, frames := openRun(t, f, runFrame)
	accepted := nextFrame(t, frames)
	receive(t, started)
	stop()
	closed := readExit(t, frames)
	require.Equal(t, accepted.Session, closed.Session)
	require.Equal(t, string(engine.EndInterrupted), closed.Reason)
	require.InDelta(t, 130, closed.Code, 0)
	require.Equal(t, "the pool shut down before the job finished", closed.Message)
	require.NoError(t, receive(t, result))
}

func TestShutdownTellsAWaitingJobThatThePoolIsStopping(t *testing.T) {
	f := newFixture(t)
	started := make(chan struct{}, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodSpawn {
			started <- struct{}{}
			<-ctx.Done()
		}
	})
	stop, result := f.start(t, 0)
	_, frames := openRun(t, f, runFrame)
	receive(t, started)
	stop()
	for {
		got := nextFrame(t, frames)
		if got.terminal() {
			require.Equal(t, frameError, got.Type)
			require.Equal(t, "shutting_down", got.Code)
			break
		}
	}
	require.NoError(t, receive(t, result))
}
