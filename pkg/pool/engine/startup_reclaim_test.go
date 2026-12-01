//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

// The running daemon does not retry a backed-off reclaim until a restart at or after its due time.
func (s *EngineSuite) TestBackedOffReclaimRequiresRestartAtOrAfterDueTime() {
	id := s.interruptShutdownReclaim()
	pending := s.load(id)
	s.Require().Equal(session.StateReclaiming, pending.State)
	s.Require().Equal(1, pending.Attempts)
	s.Require().NotEmpty(s.fake.Snapshot())
	s.assertInterruptedEnds([]string{id})

	due := Due(pending)
	s.now = due.Add(-time.Nanosecond)
	s.Equal(due, s.startupSweep())
	s.Equal(pending, s.load(id))
	s.Equal(1, s.reclaimCalls())
	s.assertInterruptedEnds([]string{id})

	s.now = due
	s.True(s.startupSweep().IsZero())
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

func (s *EngineSuite) startupSweep() time.Time {
	s.T().Helper()
	restarted := s.build(s.store)
	_, err := restarted.Reconcile(s.T().Context())
	s.Require().NoError(err)
	next, err := restarted.Sweep(s.T().Context())
	s.Require().NoError(err)
	return next
}
