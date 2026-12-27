//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestBackedOffReclaimCanRetryInTheSameEngineAtDueTime() {
	id := s.interruptShutdownReclaim()
	pending := s.load(id)
	s.Require().Equal(session.StateReclaiming, pending.State)
	s.Require().Equal(1, pending.Attempts)
	s.Require().NotEmpty(s.fake.Snapshot())
	s.assertInterruptedEnds([]string{id})

	due := Due(pending)
	s.now = due.Add(-time.Nanosecond)
	restarted := s.build(s.store)
	_, err := restarted.Reconcile(s.T().Context())
	s.Require().NoError(err)
	s.Equal(due, s.sweepWake(restarted))
	s.Equal(pending, s.load(id))
	s.Equal(1, s.reclaimCalls())
	s.assertInterruptedEnds([]string{id})

	s.now = due
	s.True(s.sweepWake(restarted).IsZero())
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Equal(2, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
	s.assertInterruptedEnds([]string{id})
}

func (s *EngineSuite) interruptShutdownReclaim() string {
	s.T().Helper()
	id := s.sessionIn(session.StateBusy).ID
	s.spawn(id)
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.fake.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			cancel()
		}
	})
	defer s.fake.SetHook(nil)
	s.Require().ErrorIs(s.eng.Shutdown(ctx), context.Canceled)
	return id
}

func (s *EngineSuite) sweepWake(eng *Engine) time.Time {
	s.T().Helper()
	next, err := eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	return next
}
