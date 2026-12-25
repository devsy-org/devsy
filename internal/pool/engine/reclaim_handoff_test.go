//go:build !windows

package engine

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func (s *EngineSuite) TestShutdownListOutageDoesNotReclaimLiveOwner() {
	f := s.setupRun()
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	adm, err := f.eng.RunWithResult(ctx, runKey, func(context.Context, string) (JobResult, error) {
		f.eng.store = expiryListOutage{s.store}
		expire(errSessionTTL)
		shutdown, cancel := context.WithTimeout(s.T().Context(), 100*time.Millisecond)
		defer cancel()
		s.Require().ErrorIs(f.eng.Shutdown(shutdown), errBoom)
		s.Len(f.provider.Snapshot(), 3)
		s.Zero(s.reclaimCalls())
		code := 7
		return JobResult{ExitCode: &code}, nil
	})
	s.Require().ErrorIs(err, ErrShuttingDown)
	s.Len(f.provider.Snapshot(), 3)
	s.Zero(s.reclaimCalls())
	s.Equal(session.StateBusy, s.load(adm.Session.ID).State)
	f.eng.store = s.store
	f.provider.FailNext(providertest.MethodReclaim, errBoom)
	s.Require().NoError(f.eng.Shutdown(s.T().Context()))
	s.Equal(2, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
	s.Equal(7, ReplayExitCode(s.load(adm.Session.ID)))
}

type stopOnReclaimAttempt struct {
	Store
	stop func()
}

func (s stopOnReclaimAttempt) CountReclaimAttempt(id string) (session.Session, error) {
	s.stop()
	return s.Store.CountReclaimAttempt(id)
}

func (s *EngineSuite) TestRunDoesNotEnterReclaimWhenStoppingDuringAttemptWrite() {
	f := s.setupRun()
	stopping := false
	f.eng.stopRequested = func() bool { return stopping }
	f.eng.store = stopOnReclaimAttempt{Store: s.store, stop: func() { stopping = true }}
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrShuttingDown)
	s.Zero(s.reclaimCalls())
	s.Equal(session.StateReclaiming, s.load(adm.Session.ID).State)
	s.Require().NoError(f.eng.Shutdown(s.T().Context()))
	s.Equal(1, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
}

func (s *EngineSuite) TestSweepDoesNotWaitForAnotherSessionsStartupCleanup() {
	f := s.setupRun()
	f.eng.provider = s.fake
	other := s.sessionIn(session.StateReady)
	s.spawn(other.ID)
	f.eng.idleTimeout = time.Nanosecond
	s.now = other.Updated.Add(time.Second)
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	cleaning, release := make(chan string, 1), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	runDone, sweepDone := make(chan error, 1), make(chan error, 1)
	s.fake.SetHook(blockCanceledStartupReclaim(other.ID, cancel, cleaning, release))
	go func() {
		_, err := f.eng.RunWithResult(ctx, runKey, unexpectedRunJob)
		runDone <- err
	}()
	var id string
	select {
	case id = <-cleaning:
	case err := <-runDone:
		s.Require().FailNow("startup did not reach cleanup", "%v", err)
	case <-time.After(3 * time.Second):
		s.Require().FailNow("startup did not reach cleanup")
	}
	go func() {
		_, err := f.eng.Sweep(s.T().Context())
		sweepDone <- err
	}()
	select {
	case err := <-sweepDone:
		s.Require().NoError(err)
	case <-time.After(5 * time.Second):
		s.Require().FailNow("Sweep waited for another session's startup cleanup")
	}
	s.Equal(session.StateDeleted, s.load(other.ID).State)
	s.Equal(session.StateReclaiming, s.load(id).State)
	resume()
	s.Require().ErrorIs(<-runDone, context.Canceled)
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Equal(2, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
}

func blockCanceledStartupReclaim(
	other string, cancel context.CancelFunc, cleaning chan<- string, release <-chan struct{},
) func(context.Context, providertest.Call) {
	return func(ctx context.Context, call providertest.Call) {
		switch {
		case call.Method == providertest.MethodStart:
			cancel()
		case call.Method == providertest.MethodReclaim && call.Session != other:
			cleaning <- call.Session
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
}

func (s *EngineSuite) TestShutdownRetriesAfterCanceledOrPanickedRunReclaim() {
	for _, tc := range []struct {
		name string
		stop func(context.Context)
		err  error
	}{
		{"deadline", func(ctx context.Context) { <-ctx.Done() }, context.DeadlineExceeded},
		{"panic", func(context.Context) { panic("provider failed") }, ErrRunPanic},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			f := s.setupRun()
			f.provider.SetHook(func(ctx context.Context, call providertest.Call) {
				if call.Method == providertest.MethodReclaim {
					tc.stop(ctx)
				}
			})
			var id string
			synctest.Test(s.T(), func(t *testing.T) {
				adm, err := f.eng.RunWithResult(t.Context(), runKey, completedRunJob)
				require.ErrorIs(t, err, tc.err)
				id = adm.Session.ID
			})
			s.Empty(f.eng.runOwners)
			s.Require().NotEmpty(f.provider.Snapshot())
			s.Equal(session.StateReclaiming, s.load(id).State)
			f.provider.SetHook(nil)
			err := f.eng.Shutdown(s.T().Context())
			s.Require().NoError(err)
			s.Equal(2, s.reclaimCalls())
			s.Equal(session.StateDeleted, s.load(id).State)
			s.Empty(f.provider.Snapshot())
		})
	}
}
