//go:build !windows

package engine

import (
	"context"
	"slices"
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
	s.Equal(2, s.reclaimCalls())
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
	s.Equal(time.Second/2, firstBudget)
	s.Equal([]string{slow, fast, slow}, calls)
	s.Equal(session.StateReclaiming, s.load(slow).State)
	s.Equal(session.StateDeleted, s.load(fast).State)
}

func (s *EngineSuite) TestShutdownAllowsOneWorkspaceToUseItsFullBudget() {
	id := s.sessionIn(session.StateBusy).ID
	s.spawn(id)
	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
			if call.Method == providertest.MethodReclaim {
				waitForReclaimDelay(ctx, 12*time.Second)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		require.NoError(t, s.eng.Shutdown(ctx))
	})
	s.Equal(1, s.reclaimCalls())
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Empty(s.fake.Snapshot())
}

func (s *EngineSuite) TestShutdownPassesUnusedTimeToRemainingWorkspaces() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 3, MaxQueued: 3})
	ids := make([]string, 0, 3)
	for range 3 {
		id := s.sessionIn(session.StateBusy).ID
		s.spawn(id)
		ids = append(ids, id)
	}
	slices.Sort(ids)
	delays := map[string]time.Duration{
		ids[0]: 4 * time.Second,
		ids[1]: 10 * time.Second,
		ids[2]: 12 * time.Second,
	}
	var calls []string
	var budgets []time.Duration
	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
			if call.Method == providertest.MethodReclaim {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				calls = append(calls, call.Session)
				budgets = append(budgets, time.Until(deadline))
				waitForReclaimDelay(ctx, delays[call.Session])
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		require.NoError(t, s.eng.Shutdown(ctx))
	})
	s.Equal(ids, calls)
	s.Equal([]time.Duration{10 * time.Second, 13 * time.Second, 16 * time.Second}, budgets)
	for _, id := range ids {
		s.Equal(session.StateDeleted, s.load(id).State)
	}
	s.Empty(s.fake.Snapshot())
}

func waitForReclaimDelay(ctx context.Context, delay time.Duration) {
	select {
	case <-time.After(delay):
	case <-ctx.Done():
	}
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
