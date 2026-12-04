//go:build !windows

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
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
	s.Equal(6, s.reclaimCalls())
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

func (s *EngineSuite) TestShutdownTimesOutSlowIDWithoutStarvingNextID() {
	a, b := s.sessionIn(session.StateBusy), s.sessionIn(session.StateBusy)
	slow, fast := min(a.ID, b.ID), max(a.ID, b.ID)
	s.spawn(slow)
	s.spawn(fast)
	var calls []string
	var firstBudget time.Duration
	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
			if call.Method != providertest.MethodReclaim {
				return
			}
			calls = append(calls, call.Session)
			if len(calls) == 1 {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				firstBudget = time.Until(deadline)
			}
			if call.Session == slow {
				<-ctx.Done()
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.ErrorIs(t, s.eng.Shutdown(ctx), ErrReclaimIncomplete)
	})
	s.Equal(time.Second/6, firstBudget)
	s.Equal([]string{slow, fast, slow, slow}, calls)
	s.Equal(session.StateReclaiming, s.load(slow).State)
	s.Equal(session.StateDeleted, s.load(fast).State)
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
