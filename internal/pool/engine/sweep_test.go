//go:build !windows

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

type twicePanickingEndStore struct {
	Store
	panics int
}

func (s *twicePanickingEndStore) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	if to == session.StateReclaiming && s.panics < 2 {
		s.panics++
		panic(runPanicCanary)
	}
	return s.Store.Transition(id, from, to, reason)
}

func (s *EngineSuite) TestSweepResumesBusyRunAfterBothEndTransitionsPanic() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	store := &twicePanickingEndStore{Store: f.eng.store}
	f.eng.store = store
	ctx := s.T().Context()
	code := 7
	adm, err := f.eng.RunWithResult(ctx, runKey, func(context.Context, string) (JobResult, error) {
		return JobResult{ExitCode: &code}, nil
	})
	s.Require().ErrorIs(err, ErrRunPanic)
	s.Equal(2, store.panics)
	before := s.load(adm.Session.ID)
	s.Require().Equal(session.StateBusy, before.State)
	s.Equal(before.ID, f.channels.openID)
	s.NotEmpty(s.fake.Snapshot())
	s.Require().Equal(&code, before.ExitCode)
	eventID, err := endEventID(before)
	s.Require().NoError(err)
	queued := s.sessionIn(session.StateQueued)
	_, promoted, err := s.store.Promote()
	s.Require().NoError(err)
	s.False(promoted)

	_, err = f.eng.Sweep(ctx)
	s.Require().NoError(err)
	got := s.load(before.ID)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(before.EndedAt, got.EndedAt)
	s.Equal(before.ExitCode, got.ExitCode)
	s.Empty(f.channels.openID)
	s.Empty(s.fake.Snapshot())
	s.assertSingleEnd(got, EndCompleted)
	s.True(slices.ContainsFunc(s.events(), func(e recordedEvent) bool { return e.ID == eventID }))
	next, promoted, err := s.store.Promote()
	s.Require().NoError(err)
	s.True(promoted)
	s.Equal(queued.ID, next.ID)
}

func (s *EngineSuite) TestSweepInterruptsUnownedBusySessionWithoutEndIntent() {
	cur := s.sessionIn(session.StateBusy)
	s.spawn(cur.ID)
	_, err := s.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	got := s.load(cur.ID)
	s.Equal(session.StateDeleted, got.State)
	s.Empty(s.fake.Snapshot())
	s.assertSingleEnd(got, EndInterrupted)
}

func (s *EngineSuite) TestSweepReclaimsUnownedWorkspaceDuringEndAuditOutage() {
	cur := s.sessionIn(session.StateBusy)
	s.spawn(cur.ID)
	s.spy.err = errBoom
	s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method != providertest.MethodReclaim {
			return
		}
		if !s.True(s.eng.mu.TryLock(), "audit-outage cleanup holds the engine mutex") {
			return
		}
		s.eng.mu.Unlock()
		s.fake.SetHook(nil)
		ending, err := s.eng.Interrupt(ctx, cur.ID)
		s.Require().ErrorIs(err, ErrReclaimIncomplete)
		s.Equal(string(EndInterrupted), ending.EndReason)
	})
	ctx := s.T().Context()
	wake, err := s.eng.Sweep(ctx)
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Empty(s.fake.Snapshot())
	pending := s.load(cur.ID)
	s.Equal(session.StateBusy, pending.State)
	s.Equal(string(EndInterrupted), pending.EndReason)
	s.Empty(s.events())

	s.spy.err = nil
	s.now = wake
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	got := s.load(cur.ID)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(pending.EndedAt, got.EndedAt)
	s.assertSingleEnd(got, EndInterrupted)
}

func (s *EngineSuite) TestSweepIsolatesPersistentSessionAuditFailure() {
	a := s.sessionIn(session.StateBusy)
	b := s.sessionIn(session.StateBusy)
	broken, healthy := min(a.ID, b.ID), max(a.ID, b.ID)
	s.spawn(broken)
	s.spawn(healthy)
	failures := 0
	s.eng.auditor = auditFunc(func(ev audit.Event) error {
		if ev.Session == broken {
			failures++
			return errBoom
		}
		return s.spy.Write(ev)
	})

	wake, err := s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(session.StateBusy, s.load(broken).State)
	s.Equal(session.StateDeleted, s.load(healthy).State)
	s.Empty(s.fake.Snapshot())
	s.Equal(1, failures)
	s.Equal(s.now.Add(5*time.Second), wake)

	next, err := s.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Equal(wake, next)
	s.Equal(1, failures)
	s.now = wake
	_, err = s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(2, failures)
}

func (s *EngineSuite) TestSweepContinuesAfterSessionCleanupDeadline() {
	a := s.sessionIn(session.StateBusy)
	b := s.sessionIn(session.StateBusy)
	slow, healthy := min(a.ID, b.ID), max(a.ID, b.ID)
	s.spawn(slow)
	s.spawn(healthy)

	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
			if call.Method == providertest.MethodReclaim && call.Session == slow {
				<-ctx.Done()
			}
		})
		_, err := s.eng.Sweep(t.Context())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NoError(t, t.Context().Err())
	})
	s.Equal(session.StateReclaiming, s.load(slow).State)
	s.Equal(session.StateDeleted, s.load(healthy).State)
}

func (s *EngineSuite) TestSweepReleasesEngineLockForBoundedProviderCalls() {
	cur := s.sessionIn(session.StateReclaiming)
	other := s.sessionIn(session.StateQueued)
	s.now = cur.Updated
	s.spawn(cur.ID)
	var calls []providertest.Method
	s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
		calls = append(calls, call.Method)
		if !s.True(s.eng.mu.TryLock(), "%s holds the engine mutex", call.Method) {
			return
		}
		s.eng.mu.Unlock()
		deadline, _ := ctx.Deadline()
		s.Positive(time.Until(deadline))
		s.LessOrEqual(time.Until(deadline), 30*time.Second)
		if call.Method == providertest.MethodReclaim {
			reclaiming, err := s.eng.Reclaim(ctx, cur.ID)
			s.Require().ErrorIs(err, ErrReclaimIncomplete)
			s.Equal(1, reclaiming.Attempts)
			_, err = s.eng.BeginReclaim(other.ID, EndInterrupted)
			s.NoError(err, "another session can advance during provider reclaim")
		}
	})
	_, err := s.eng.Sweep(context.Background())
	s.Require().NoError(err)
	s.Equal([]providertest.Method{providertest.MethodReclaim, providertest.MethodList}, calls)
	s.Equal(session.StateReclaiming, s.load(other.ID).State)
}

func (s *EngineSuite) TestSweepLeavesBusySessionWithLiveOwnerAlone() {
	f := s.setupRun()
	ctx, cancel := context.WithCancel(s.T().Context())
	started, done := make(chan string, 1), make(chan error, 1)
	go func() {
		_, err := f.eng.Run(ctx, runKey, func(ctx context.Context, id string) error {
			started <- id
			<-ctx.Done()
			return ctx.Err()
		})
		done <- err
	}()
	defer func() {
		cancel()
		s.ErrorIs(<-done, context.Canceled)
	}()
	id := <-started
	_, err := f.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(session.StateBusy, s.load(id).State)
	s.Equal(id, f.channels.openID)
	s.NotEmpty(s.fake.Snapshot())
	s.Zero(s.reclaimCalls())
}
