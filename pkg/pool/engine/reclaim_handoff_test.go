//go:build !windows

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

func (s *EngineSuite) TestExpiredRunReclaimsAfterShutdownListOutage() {
	f := s.setupRun()
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	code := 7
	adm, err := f.eng.RunWithResult(
		ctx,
		runKey,
		func(_ context.Context, _ string) (JobResult, error) {
			f.eng.store = expiryListOutage{s.store}
			expire(errSessionTTL)
			s.Require().ErrorIs(f.eng.Shutdown(s.T().Context()), errBoom)
			s.Require().Len(f.provider.Snapshot(), 3)
			s.Zero(s.reclaimCalls(), "shutdown must not remove resources while the job owns them")
			return JobResult{ExitCode: &code}, nil
		},
	)
	s.NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
	s.Empty(f.eng.openChannels)
	got := s.load(adm.Session.ID)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(code, ReplayExitCode(got))
	s.assertSingleEnd(got, EndCompleted)
}

func (s *EngineSuite) TestCanceledStartupCleanupDoesNotBlockUnrelatedSweep() {
	f := s.setupRun()
	f.eng.provider = s.fake
	other := s.sessionIn(session.StateReady)
	s.spawn(other.ID)
	f.eng.idleTimeout = time.Nanosecond
	s.now = other.Updated.Add(time.Second)

	ctx, cancel := context.WithTimeout(s.T().Context(), 4*time.Second)
	defer cancel()
	cleaning, release := make(chan string, 1), make(chan struct{})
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
		close(release)
		s.Require().FailNow("startup did not reach cleanup", "%v", err)
	case <-time.After(4 * time.Second):
		close(release)
		<-runDone
		s.Require().FailNow("startup did not reach cleanup")
	}

	go func() {
		defer close(sweepDone)
		_, err := f.eng.Sweep(s.T().Context())
		sweepDone <- err
	}()
	s.assertSweepDuringStartupCleanup(f.eng, sweepDone, other.ID, id)
	close(release)
	s.ErrorIs(<-runDone, context.Canceled)
	<-sweepDone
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

func (s *EngineSuite) assertSweepDuringStartupCleanup(
	eng *Engine, sweepDone <-chan error, other, starting string,
) {
	s.T().Helper()
	select {
	case err := <-sweepDone:
		s.NoError(err)
	case <-time.After(time.Second):
		s.Fail("unrelated sweep stalled behind canceled startup cleanup")
		return
	}
	s.Equal(session.StateDeleted, s.load(other).State)
	s.Equal(session.StateReclaiming, s.load(starting).State)
	s.Equal(2, s.reclaimCalls(), "Sweep must skip the claimed session")
	_, err := eng.Reclaim(s.T().Context(), starting)
	s.ErrorIs(err, ErrReclaimIncomplete)
	ctx, cancel := context.WithTimeout(s.T().Context(), 50*time.Millisecond)
	defer cancel()
	err = eng.Shutdown(ctx)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(2, s.reclaimCalls(), "Shutdown must wait rather than repeat the claim")
}

func (s *EngineSuite) TestRunCleanupClaimReleasedAfterCanceledOrPanickedReclaim() {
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
			s.Empty(f.eng.runCleanups)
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
