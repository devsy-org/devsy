//go:build !windows

package engine

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

func (s *EngineSuite) TestShutdownRetriesExpiredRunAfterListOutage() {
	f := s.setupRun()
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	inJob, listed, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseJob := sync.OnceFunc(func() { close(release) })
	defer releaseJob()
	outage := signaledListOutage{Store: s.store, notify: sync.OnceFunc(func() { close(listed) })}
	f.provider.FailNext(providertest.MethodReclaim, errBoom)
	runDone, shutdownDone := make(chan error, 1), make(chan error, 1)
	job := expiryHandoffJob{outage: outage, inJob: inJob, release: release, expire: expire}
	go func() {
		_, err := f.eng.RunWithResult(ctx, runKey, job.run(f.eng))
		runDone <- err
	}()
	s.Require().True(waitForHandoffSignal(inJob), "run did not enter its job")
	before, err := s.store.List()
	s.Require().NoError(err)
	s.Require().Len(before, 1)
	s.Require().Len(f.provider.Snapshot(), 3)
	shutdownCtx, cancel := context.WithTimeout(s.T().Context(), 3*time.Second)
	defer cancel()
	go func() { shutdownDone <- f.eng.Shutdown(shutdownCtx) }()
	s.Require().True(waitForHandoffSignal(listed), "shutdown did not read inventory")
	early, shutdownErr := shutdownReturnedEarly(shutdownDone)
	s.Zero(s.reclaimCalls(), "shutdown must not remove resources while the job owns them")
	releaseJob()
	s.ErrorIs(<-runDone, ErrReclaimIncomplete)
	if !early {
		shutdownErr = <-shutdownDone
	}
	s.ErrorIs(shutdownErr, errBoom)
	s.NotErrorIs(shutdownErr, ErrReclaimIncomplete)
	s.False(early, "shutdown must wait for the expired owner to finish")
	s.Equal(2, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
	s.Empty(f.eng.openChannels)
	got := s.load(before[0].ID)
	s.Equal(7, ReplayExitCode(got))
	s.assertSingleEnd(got, EndCompleted)
}

type signaledListOutage struct {
	Store
	notify func()
}

func (s signaledListOutage) List() ([]session.Session, error) {
	s.notify()
	return nil, errBoom
}

type expiryHandoffJob struct {
	outage  Store
	inJob   chan<- struct{}
	release <-chan struct{}
	expire  context.CancelCauseFunc
}

func (j expiryHandoffJob) run(eng *Engine) func(context.Context, string) (JobResult, error) {
	return func(context.Context, string) (JobResult, error) {
		eng.store = j.outage
		j.expire(errSessionTTL)
		close(j.inJob)
		<-j.release
		code := 7
		return JobResult{ExitCode: &code}, nil
	}
}

func waitForHandoffSignal(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(3 * time.Second):
		return false
	}
}

func shutdownReturnedEarly(done <-chan error) (bool, error) {
	select {
	case err := <-done:
		return true, err
	case <-time.After(100 * time.Millisecond):
		return false, nil
	}
}

func (s *EngineSuite) TestShutdownListOutageWaitForOwnerUsesRemainingGrace() {
	cur := s.sessionIn(session.StateBusy)
	s.eng.runOwners[cur.ID] = true
	s.eng.store = expiryListOutage{s.store}
	const grace = time.Second
	synctest.Test(s.T(), func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), grace)
		defer cancel()
		err := s.eng.Shutdown(ctx)
		require.ErrorIs(t, err, errBoom)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, ErrReclaimIncomplete)
		require.Equal(t, grace, time.Since(start))
	})
	s.Zero(s.reclaimCalls())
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
