//go:build !windows

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestMissingExpiryRowDoesNotAuthorizeReclaim() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	cur := s.sessionIn(session.StateBusy)
	s.spawnTracked(cur)
	s.eng.trackExpiry(cur, session.EndResult{}, true)
	s.Require().NoError(os.Remove(filepath.Join(s.sessionsDir, cur.ID+".json")))
	ctx := s.T().Context()
	resources := s.fake.Snapshot()
	s.Require().NotEmpty(resources)
	_, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Zero(s.reclaimCalls())
	s.ElementsMatch(resources, s.fake.Snapshot())
	adm, err := s.store.Admit("next")
	s.Require().NoError(err)
	next, err := s.eng.promoteRun(adm.Session)
	s.Require().NoError(err)
	s.Equal(session.StateSpawning, next.State)
	s.NotContains(s.eng.expiries, cur.ID)
	s.Require().NoError(s.eng.Shutdown(ctx))
	s.NotContains(s.fake.Calls(), providertest.Call{
		Method:  providertest.MethodReclaim,
		Pool:    testPool,
		Session: cur.ID,
	})
	s.ElementsMatch(resources, s.fake.Snapshot())
}

func (s *EngineSuite) TestMissingRowAfterRemovalReleasesSlotOnlyWithInventory() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	cur := s.sessionIn(session.StateReclaiming)
	s.spawnTracked(cur)
	s.eng.trackExpiry(cur, session.EndResult{}, true)
	s.now = Due(cur)
	store := &ttlWriteStore{Store: s.store, blocked: writeDeleted}
	s.eng.store = store
	_, err := s.eng.Reclaim(s.T().Context(), cur.ID)
	s.Require().ErrorIs(err, errBoom)
	s.Require().Empty(s.fake.Snapshot())
	s.Require().Equal(session.StateReclaiming, s.load(cur.ID).State)
	s.Require().NoError(os.Remove(filepath.Join(s.sessionsDir, cur.ID+".json")))
	adm, err := s.store.Admit("next")
	s.Require().NoError(err)
	store.blocked = listSessions
	_, err = s.eng.promoteRun(adm.Session)
	s.Require().ErrorIs(err, errBoom)
	s.Contains(s.eng.expiries, cur.ID)
	s.Equal(session.StateQueued, s.load(adm.Session.ID).State)
	store.blocked = ""
	next, err := s.eng.promoteRun(adm.Session)
	s.Require().NoError(err)
	s.Equal(session.StateSpawning, next.State)
	s.NotContains(s.eng.expiries, cur.ID)
	s.Equal(1, s.reclaimCalls())
}

func (s *EngineSuite) TestRejectedRunsDoNotRetainDurablyUnstartedExpiry() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	f.eng.ttl = time.Minute
	s.sessionIn(session.StateBusy)
	s.fake.SetError(providertest.MethodList, errBoom)
	for i := range 16 {
		key := fmt.Sprintf("rejected-%d", i)
		adm, err := f.eng.RunWithResult(s.T().Context(), key, unexpectedRunJob)
		s.Require().ErrorIs(err, session.ErrPoolFull)
		s.Require().ErrorIs(err, ErrReclaimIncomplete)
		cur := s.load(adm.Session.ID)
		s.Require().Equal(session.StateReclaiming, cur.State)
		s.Require().False(cur.Started)
	}
	s.Empty(f.eng.expiries)
}

func (s *EngineSuite) TestQueuedExpiryKeepsAnUncertainTransitionUntilItIsObserved() {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store, blocked: writeSyncRead}
	f.eng.store, f.eng.ttl = store, time.Minute
	q := s.sessionIn(session.StateQueued)
	s.now = q.Created.Add(f.eng.ttl)
	_, err := f.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.Require().True(f.eng.queueExpiry.marks[q.ID])
	cur := s.load(q.ID)
	s.Require().Equal(session.StateReclaiming, cur.State)
	s.Require().False(cur.Started)

	store.blocked = ""
	s.fake.SetError(providertest.MethodList, errBoom)
	s.now = s.now.Add(sweepErrorDelay)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.NotContains(f.eng.queueExpiry.marks, q.ID)
}

func (s *EngineSuite) TestSweepKeepsHealthyExpiryBackoffAndReclaimAudit() {
	cur := s.expiredReadyWorkspace()
	ctx := s.T().Context()
	s.fake.FailNext(providertest.MethodReclaim, errBoom)
	_, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	counted := s.load(cur.ID)
	s.Require().Equal(1, counted.Attempts)
	s.now = counted.Updated
	wake, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(Due(counted), wake)
	s.Equal(1, s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())

	s.now = wake
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(2, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
	s.assertAuditedExpiryReclaims(cur.ID, resultPartial, resultDeleted)
}

func (s *EngineSuite) TestSweepResumesAuditedExpiryRetryAfterRowReloadRecovers() {
	cur := s.expiredReadyWorkspace()
	ctx := s.T().Context()
	s.fake.FailNext(providertest.MethodReclaim, errBoom)
	_, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	counted := s.load(cur.ID)
	store := &ttlWriteStore{Store: s.store, blocked: readSession}
	s.eng.store = store
	s.now = Due(counted)
	wake, err := s.eng.Sweep(ctx)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(s.now.Add(sweepErrorDelay), wake)
	s.Equal(1, s.reclaimCalls())

	s.NotEmpty(s.fake.Snapshot())
	store.blocked = ""
	s.now = wake
	_, err = s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(2, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
	s.assertAuditedExpiryReclaims(cur.ID, resultPartial, resultDeleted)
}

func (s *EngineSuite) expiredReadyWorkspace() session.Session {
	s.T().Helper()
	cur := s.sessionIn(session.StateReady)
	s.eng.ttl = time.Nanosecond
	s.spawnTracked(cur)
	s.now = cur.Created.Add(s.eng.ttl)
	return cur
}

func (s *EngineSuite) spawnTracked(cur session.Session) {
	s.T().Helper()
	s.Require().NoError(s.eng.reserveExpiry(cur))
	s.spawn(cur.ID)
}

func (s *EngineSuite) assertAuditedExpiryReclaims(id string, want ...string) {
	s.T().Helper()
	var results []string
	for _, ev := range s.events() {
		if ev.Type == envelope.AuditSessionReclaim && ev.Session == id {
			result, _ := ev.Data["devsy.reclaim.result"].(string)
			results = append(results, result)
			s.InDelta(len(results), ev.Data["devsy.reclaim.attempts"], 0)
		}
	}
	s.Equal(want, results)
}

type expiryRowStore struct {
	Store
	id   string
	edit func(session.Session) session.Session
}

func (s expiryRowStore) Load(id string) (session.Session, error) {
	cur, err := s.Store.Load(id)
	if err == nil && id == s.id {
		cur = s.edit(cur)
	}
	return cur, err
}

func (s *EngineSuite) TestLegacyExpiryDoesNotRequireStartedFlag() {
	for _, state := range []session.State{session.StateReady, session.StateReclaiming} {
		s.Run(string(state), func() {
			s.SetupTest()
			cur := s.sessionIn(state)
			s.spawn(cur.ID)
			s.eng.ttl, s.now = time.Minute, cur.Created.Add(time.Minute)
			store := &ttlWriteStore{Store: s.store, blocked: writeAttempt}
			if state == session.StateReady {
				store.blocked = writeEndState
			}
			s.eng.store = expiryRowStore{
				Store: store,
				id:    cur.ID,
				edit: func(row session.Session) session.Session {
					row.Started, row.Seq = false, 0
					return row
				},
			}
			wake, err := s.eng.Sweep(s.T().Context())
			s.Require().ErrorIs(err, errBoom)
			s.Zero(s.reclaimCalls())
			s.NotEmpty(s.fake.Snapshot())
			store.blocked = ""
			s.now = wake
			_, err = s.eng.Sweep(s.T().Context())
			s.Require().NoError(err)
			s.Empty(s.fake.Snapshot())
		})
	}
}

func (s *EngineSuite) TestSweepStopsClaimingExpiriesDuringShutdownHandoff() {
	for range 2 {
		cur := s.sessionIn(session.StateReclaiming)
		s.spawnTracked(cur)
		s.eng.trackExpiry(cur, session.EndResult{}, true)
		s.now = cur.Updated
	}
	requested := false
	s.eng.stopRequested = func() bool { return requested }
	s.fake.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			requested = true
		}
	})
	ctx := s.T().Context()
	_, err := s.eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
	s.Require().NoError(s.eng.Shutdown(ctx))
	s.Empty(s.fake.Snapshot())
}

func (s *EngineSuite) TestForeignRowRefusalCancelsRememberedExpiry() {
	cur := s.sessionIn(session.StateBusy)
	s.spawnTracked(cur)
	s.eng.trackExpiry(cur, session.EndResult{}, true)
	s.eng.store = expiryRowStore{
		Store: s.store,
		id:    cur.ID,
		edit: func(row session.Session) session.Session {
			row.Pool = "another-pool"
			return row
		},
	}
	_, err := s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, ErrForeignPool)
	s.NotContains(s.eng.expiries, cur.ID)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
}
