//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestShutdownRecordsEveryEndBeforeReclaimDeadline() {
	ids := []string{s.sessionIn(session.StateBusy).ID, s.sessionIn(session.StateBusy).ID}
	for _, id := range ids {
		s.spawn(id)
	}
	ctx, cancel := context.WithTimeout(s.T().Context(), time.Second)
	defer cancel()
	s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			<-ctx.Done()
		}
	})
	s.ErrorIs(s.eng.Shutdown(ctx), context.DeadlineExceeded)
	s.Equal(1, s.reclaimCalls())
	for _, id := range ids {
		s.Equal(session.StateReclaiming, s.load(id).State)
	}
	s.assertInterruptedEnds(ids)

	s.fake.SetHook(nil)
	s.now = time.Now().Add(backoffMax)
	restarted := s.build(s.store)
	_, err := restarted.Reconcile(s.T().Context())
	s.Require().NoError(err)
	_, err = restarted.Sweep(s.T().Context())
	s.Require().NoError(err)
	for _, id := range ids {
		s.Equal(session.StateDeleted, s.load(id).State)
	}
	s.Empty(s.fake.Snapshot())
	s.assertInterruptedEnds(ids)
}

func (s *EngineSuite) assertInterruptedEnds(ids []string) {
	ends := map[string][]any{}
	for _, ev := range s.events() {
		if ev.Type == envelope.AuditSessionEnd {
			ends[ev.Session] = append(ends[ev.Session], ev.Data[attrkey.SessionEndReason])
		}
	}
	for _, id := range ids {
		s.Equal([]any{string(EndInterrupted)}, ends[id])
	}
}
