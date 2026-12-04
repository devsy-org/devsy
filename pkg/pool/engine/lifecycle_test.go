//go:build !windows

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestSweepExpiresReadyAndIdleAtTheDeadline() {
	for _, state := range []session.State{session.StateReady, session.StateIdle} {
		s.Run(string(state), func() {
			s.SetupTest()
			s.eng.idleTimeout, s.eng.ttl = time.Minute, time.Hour
			cur := s.sessionIn(state)
			s.checkSweepDeadline(cur, cur.Updated.Add(time.Minute), EndIdle)
		})
	}
}

func (s *EngineSuite) TestSweepTTLWinsWhenBothDeadlinesAreEqual() {
	cur := s.sessionIn(session.StateReady)
	s.eng.ttl = time.Hour
	deadline := cur.Created.Add(time.Hour)
	s.eng.idleTimeout = deadline.Sub(cur.Updated)
	s.checkSweepDeadline(cur, deadline, EndTTL)
}

func (s *EngineSuite) checkSweepDeadline(
	cur session.Session,
	deadline time.Time,
	reason EndReason,
) {
	s.T().Helper()
	s.spawn(cur.ID)
	ctx := s.T().Context()
	s.now = deadline.Add(-time.Nanosecond)
	next, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.True(next.Equal(deadline))
	s.Equal(cur, s.load(cur.ID))
	s.NotEmpty(s.fake.Snapshot())
	s.Empty(s.events())

	s.now = deadline
	next, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.True(next.IsZero())
	s.Equal(session.StateDeleted, s.load(cur.ID).State)
	s.Empty(s.fake.Snapshot())
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.assertSingleEnd(s.load(cur.ID), reason)
}

func (s *EngineSuite) TestSweepExpiresQueuedSessionWithoutSpawning() {
	s.eng.ttl = time.Hour
	cur := s.sessionIn(session.StateQueued)
	ctx := s.T().Context()
	s.now = cur.Created.Add(time.Hour - time.Nanosecond)
	next, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.True(next.Equal(cur.Created.Add(time.Hour)))
	s.Equal(session.StateQueued, s.load(cur.ID).State)

	s.now = next
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(session.StateReclaiming, s.load(cur.ID).State)
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, s.load(cur.ID).State)
	s.assertSingleEnd(s.load(cur.ID), EndTTL)
}

func (s *EngineSuite) TestRunDoesNotStartAnExpiredQueuedSession() {
	f := s.setupRun()
	f.eng.ttl = time.Hour
	queued, err := s.store.Admit(runKey)
	s.Require().NoError(err)
	s.now = queued.Session.Created.Add(f.eng.ttl)
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	s.Require().ErrorIs(err, errSessionTTL)
	s.True(adm.Existing)
	s.Equal(queued.Session.ID, adm.Session.ID)
	s.Equal(session.StateDeleted, adm.Session.State)
	s.NotContains(f.channels.log, stepSpawn)
	s.assertSingleEnd(adm.Session, EndTTL)
}

func (s *EngineSuite) TestRunExpiresDuringSpawnOrJob() {
	parent := s.T()
	for _, phase := range []string{"spawn", "job"} {
		s.Run(phase, func() {
			synctest.Test(s.T(), func(t *testing.T) {
				s.SetT(t)
				defer s.SetT(parent)
				s.SetupTest()
				s.checkOwnedTTL(t, phase)
			})
		})
	}
}

func (s *EngineSuite) checkOwnedTTL(t *testing.T, phase string) {
	t.Helper()
	f := s.setupRun()
	f.eng.now, f.eng.ttl = time.Now, time.Minute
	f.eng.spawnTimeout = 2 * time.Minute
	wait := func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	jobCalled := false
	if phase == "spawn" {
		f.provider.wait = wait
	}
	start := time.Now()
	adm, err := f.eng.Run(t.Context(), runKey, func(ctx context.Context, id string) error {
		jobCalled = true
		err := wait(ctx, id)
		_, sweepErr := f.eng.Sweep(t.Context())
		s.Require().NoError(sweepErr)
		s.Equal(session.StateBusy, s.load(id).State)
		s.NotEmpty(f.provider.Snapshot())
		return err
	})
	s.Require().ErrorIs(err, errSessionTTL)
	s.Equal(phase == "job", jobCalled)
	s.Equal(time.Minute, time.Since(start))
	s.Equal(session.StateDeleted, adm.Session.State)
	s.Empty(f.provider.Snapshot())
	s.Equal([]string{stepReclaim, stepClose}, f.channels.log[len(f.channels.log)-2:])
	s.assertSingleEnd(adm.Session, EndTTL)
}

func (s *EngineSuite) TestRunKeepsJobTimeoutIfTTLExpiresBeforeJobReturns() {
	f := s.setupRun()
	f.eng.ttl = time.Hour
	ctx, cancel := context.WithCancelCause(s.T().Context())
	defer cancel(nil)
	adm, err := f.eng.RunWithResult(ctx, runKey, func(context.Context, string) (JobResult, error) {
		cancel(errSessionTTL)
		return JobResult{TimedOut: true}, nil
	})
	s.Require().NoError(err)
	s.assertSingleEnd(adm.Session, EndJobTimeout)
	s.Equal(124, ReplayExitCode(adm.Session))
}
