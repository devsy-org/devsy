package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestRunWaitsForItsTurnWhenAsked() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	older := s.sessionIn(session.StateQueued)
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
	_, err := f.eng.Interrupt(s.T().Context(), older.ID)
	s.Require().NoError(err)
	s.Require().NoError(<-ran)
	s.Equal(1, jobs)
}

func (s *EngineSuite) TestCancelledWaitEndsTheQueuedRun() {
	f := s.setupRun()
	f.eng.waitForSlot = true
	s.sessionIn(session.StateQueued)
	ctx, cancel := context.WithTimeout(s.T().Context(), 3*slotPoll)
	defer cancel()
	adm, err := f.eng.Run(ctx, runKey, func(context.Context, string) error { return nil })
	s.Require().ErrorIs(err, context.DeadlineExceeded)
	s.Equal(session.StateDeleted, adm.Session.State)
}
