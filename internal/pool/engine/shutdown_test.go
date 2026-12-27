//go:build !windows

package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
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
	s.Require().ErrorIs(s.eng.Shutdown(ctx), context.DeadlineExceeded)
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

type deadlineDeleteStore struct {
	Store
	fail, publish, failReload, writeFailed bool
	readbacks                              int
}

func (s *deadlineDeleteStore) Load(id string) (session.Session, error) {
	if s.writeFailed {
		s.readbacks++
		if s.failReload {
			return session.Session{}, errBoom
		}
	}
	return s.Store.Load(id)
}

func (s *deadlineDeleteStore) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	if to != session.StateDeleted {
		return s.Store.Transition(id, from, to, reason)
	}
	time.Sleep(2 * time.Second)
	if s.fail && !s.publish {
		s.writeFailed = true
		return session.Session{}, errBoom
	}
	cur, err := s.Store.Transition(id, from, to, reason)
	if s.fail && err == nil {
		s.writeFailed = true
		return session.Session{}, errBoom
	}
	return cur, err
}

type failingShutdownChannel struct{ SessionChannel }

func (failingShutdownChannel) Close() error { return errBoom }

func (s *EngineSuite) TestShutdownDeadlineDuringDeleteWrite() {
	for _, tc := range []struct {
		name                   string
		writeFails, closeFails bool
	}{
		{name: "settled"},
		{name: "settled with close error", closeFails: true},
		{name: "unsettled with write error", writeFails: true},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			id := s.sessionIn(session.StateReclaiming).ID
			s.spawn(id)
			if tc.closeFails {
				s.eng.openChannels[id] = failingShutdownChannel{}
			}
			s.eng.store = &deadlineDeleteStore{Store: s.store, fail: tc.writeFails}
			synctest.Test(s.T(), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				err := s.eng.Shutdown(ctx)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Equal(t, tc.writeFails, errors.Is(err, ErrReclaimIncomplete))
				require.Equal(t, tc.writeFails || tc.closeFails, errors.Is(err, errBoom))
			})
			want := session.StateDeleted
			if tc.writeFails {
				want = session.StateReclaiming
			}
			s.Equal(want, s.load(id).State)
			s.Equal(1, s.reclaimCalls())
			s.Empty(s.fake.Snapshot())
		})
	}
}

func (s *EngineSuite) TestShutdownReloadsPublishedDeleteAfterDeadline() {
	for _, tc := range []struct {
		name       string
		failReload bool
	}{
		{name: "readback"},
		{name: "readback error", failReload: true},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			id := s.sessionIn(session.StateReclaiming).ID
			s.spawn(id)
			store := &deadlineDeleteStore{
				Store: s.store, fail: true, publish: true, failReload: tc.failReload,
			}
			s.eng.store = store
			synctest.Test(s.T(), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				err := s.eng.Shutdown(ctx)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorIs(t, err, errBoom)
				require.Equal(t, tc.failReload, errors.Is(err, ErrReclaimIncomplete))
			})
			s.Equal(1, store.readbacks)
			s.Equal(1, s.reclaimCalls())
			s.Equal(session.StateDeleted, s.load(id).State)
			s.Empty(s.fake.Snapshot())
		})
	}
}

func (s *EngineSuite) TestShutdownUsesRemainingTimeInMainOrder() {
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
	s.Equal([]time.Duration{30 * time.Second, 26 * time.Second, 16 * time.Second}, budgets)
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
