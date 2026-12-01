//go:build !windows

package engine

import (
	"context"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/session"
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
