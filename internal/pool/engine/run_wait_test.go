//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestRunWaitsForItsTurnWhenAsked() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	older := s.sessionIn(session.StateQueued)
	f.eng.runOwners[older.ID] = true
	ran := make(chan error, 1)
	jobs := 0
	go func() {
		_, err := f.eng.Run(context.Background(), runKey,
			func(context.Context, string) error { jobs++; return nil })
		ran <- err
	}()
	select {
	case err := <-ran:
		s.Require().Failf("run did not wait", "%v", err)
	case <-time.After(3 * slotPoll):
	}
	f.eng.mu.Lock()
	delete(f.eng.runOwners, older.ID)
	f.eng.mu.Unlock()
	s.Require().NoError(<-ran)
	s.Equal(1, jobs)
}

func (s *EngineSuite) TestCancelledWaitEndsTheQueuedRun() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	older := s.sessionIn(session.StateQueued)
	f.eng.runOwners[older.ID] = true
	ctx, cancel := context.WithTimeout(s.T().Context(), 3*slotPoll)
	defer cancel()
	adm, err := f.eng.Run(ctx, runKey, func(context.Context, string) error { return nil })
	s.Require().ErrorIs(err, context.DeadlineExceeded)
	s.Equal(session.StateDeleted, adm.Session.State)
}

func (s *EngineSuite) TestRunDoesNotWaitBehindAnAbandonedRun() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	older := s.sessionIn(session.StateQueued)
	_, err := f.eng.Run(s.T().Context(), runKey,
		func(context.Context, string) error { return nil })
	s.Require().NoError(err)
	all, err := f.eng.store.List()
	s.Require().NoError(err)
	for _, one := range all {
		if one.ID == older.ID {
			s.NotEqual(session.StateQueued, one.State)
		}
	}
}

func (s *EngineSuite) TestAbandonedRunsDoNotFillTheQueue() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	for {
		if _, err := f.eng.store.Admit(s.T().Name() + time.Now().String()); err != nil {
			s.Require().ErrorIs(err, session.ErrPoolFull)
			break
		}
	}
	jobs := 0
	_, err := f.eng.Run(s.T().Context(), runKey,
		func(context.Context, string) error { jobs++; return nil })
	s.Require().NoError(err)
	s.Equal(1, jobs)
}
