//go:build linux || darwin

package daemon

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

type promotionBarrier struct {
	engine.Store
	promoting  chan struct{}
	endArrived chan struct{}
}

func (b promotionBarrier) Promote() (session.Session, bool, error) {
	close(b.promoting)
	<-b.endArrived
	return b.Store.Promote()
}

func TestEndFollowsOwnerRegisteredAfterInitialLookup(t *testing.T) {
	f := newFixture(t)
	svc, barrier := promotionService(t, f)
	queued, err := svc.store.Admit("work")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), testWait)
	defer cancel()
	jobStarted, jobCanceled := make(chan struct{}), make(chan error, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			close(jobStarted)
			<-ctx.Done()
			jobCanceled <- ctx.Err()
		}
	})
	interrupt := svc.interrupt
	missed := make(chan struct{})
	svc.interrupt = func(ctx context.Context, id string) (session.Session, error) {
		close(missed)
		select {
		case <-barrier.promoting:
		case <-ctx.Done():
		}
		close(barrier.endArrived)
		select {
		case <-jobStarted:
			return interrupt(ctx, id)
		case <-ctx.Done():
			return session.Session{}, ctx.Err()
		}
	}
	endResult, runResult := make(chan frame, 1), make(chan frame, 1)
	go svc.end(ctx, request{Session: queued.Session.ID}, collectTerminal(endResult))
	receive(t, missed)
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.serveRun(ctx, request{
			RequestID: "work", Agent: agentCommand{Argv: []string{testAgent}},
		}, collectTerminal(runResult))
	}()
	defer func() {
		cancel()
		receive(t, done)
	}()

	ended := receive(t, endResult)
	require.Equal(t, frameExit, ended.Type, "%+v", ended)
	require.Equal(t, string(engine.EndInterrupted), ended.Reason)
	select {
	case err := <-jobCanceled:
		require.ErrorIs(t, err, context.Canceled)
	default:
		t.Fatal("end reclaimed the session without canceling its owner")
	}
	require.Equal(t, ended, receive(t, runResult))
}

func collectTerminal(result chan<- frame) func(frame) error {
	return func(f frame) error {
		if f.terminal() {
			result <- f
		}
		return nil
	}
}

func promotionService(t *testing.T, f fixture) (*runService, promotionBarrier) {
	t.Helper()
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	store, err := session.OpenStore(f.layout.SessionsDir(), testPool, lock,
		session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	writer, err := auditWriter(f.cfg.Pool, f.layout, lock)
	require.NoError(t, err)
	hub := channel.NewHub(nil)
	t.Cleanup(func() { require.NoError(t, hub.Close()) })
	barrier := promotionBarrier{store, make(chan struct{}), make(chan struct{})}
	eng, err := engine.New(engine.Config{
		Pool: testPool, Store: barrier, Audit: writer, Provider: f.b,
		Channels:  eventChannels{Hub: hub, backend: f.b, writer: writer},
		SpawnSpec: f.cfg.SpawnSpec,
	})
	require.NoError(t, err)
	cfg := runtimeConfig{f.cfg, lock, store, writer, f.layout.SocketPath()}
	return cfg.runService(eng, f.b), barrier
}
