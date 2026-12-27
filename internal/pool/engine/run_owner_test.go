//go:build !windows

package engine

import (
	"context"

	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestInterruptRefusesLiveRunOwner() {
	f := s.setupRun()
	ctx, cancel := context.WithCancel(s.T().Context())
	done := make(chan error, 1)
	started := make(chan string, 1)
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
	_, err := f.eng.Interrupt(ctx, id)
	s.Require().ErrorIs(err, ErrHasOwner)
	s.Equal(session.StateBusy, s.load(id).State)
	s.Zero(s.reclaimCalls())
}

func (s *EngineSuite) TestInterruptEndsUnownedSession() {
	cur := s.sessionIn(session.StateQueued)
	ended, err := s.eng.Interrupt(s.T().Context(), cur.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, ended.State)
	s.Equal(string(EndInterrupted), ended.EndReason)
}
