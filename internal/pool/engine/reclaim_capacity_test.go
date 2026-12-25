//go:build !windows

package engine

import (
	"path/filepath"

	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestPrePublicationDeleteErrorCapacity() {
	for _, tc := range []struct {
		name   string
		queued int
		proven bool
	}{
		{"admission", 0, true},
		{"promotion", 1, true},
		{"unconfirmed admission", 0, false},
		{"unconfirmed promotion", 1, false},
	} {
		s.Run(tc.name, func() {
			s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: tc.queued})
			f, row := s.runWithFailedDelete(tc.proven)
			f.eng.store = s.store
			job, wantErr := completedRunJob, error(nil)
			if !tc.proven {
				job, wantErr = unexpectedRunJob, session.ErrPoolFull
			}
			next, err := f.eng.RunWithResult(s.T().Context(), "unrelated", job)
			s.Require().ErrorIs(err, wantErr)
			if tc.proven {
				s.Equal(session.StateDeleted, next.Session.State)
			}
			s.Equal(row, s.load(row.ID))
		})
	}
}

func (s *EngineSuite) TestRestartRequiresNewRemovalProofForCapacity() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1})
	_, row := s.runWithFailedDelete(true)
	s.reopenCapacityStore()
	restarted := s.setupRun()
	restarted.eng.store = &ttlWriteStore{Store: s.store, blocked: writeDeleted}
	ctx := s.T().Context()
	_, err := restarted.eng.RunWithResult(ctx, "after-restart", unexpectedRunJob)
	s.Require().ErrorIs(err, session.ErrPoolFull)
	s.fake.FailNext(providertest.MethodList, errBoom)
	s.now = Due(row)
	_, err = restarted.eng.Sweep(ctx)
	s.Require().NoError(err)
	_, err = restarted.eng.RunWithResult(ctx, "after-restart", unexpectedRunJob)
	s.Require().ErrorIs(err, session.ErrPoolFull)
	s.now = Due(s.load(row.ID))
	_, err = restarted.eng.Sweep(ctx)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(session.StateReclaiming, s.load(row.ID).State)
	restarted.eng.store = s.store
	got, err := restarted.eng.RunWithResult(ctx, "after-restart", completedRunJob)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.Session.State)
}

func (s *EngineSuite) TestReclaimAuditFailureDoesNotFreeStoreCapacity() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1})
	f := s.setupRun()
	f.auditor.reject = eventReclaim
	ctx := s.T().Context()
	first, err := f.eng.RunWithResult(ctx, runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(session.StateReclaiming, s.load(first.Session.ID).State)
	s.Empty(f.provider.Snapshot())
	_, err = f.eng.RunWithResult(ctx, "unrelated", unexpectedRunJob)
	s.ErrorIs(err, session.ErrPoolFull)
}

func (s *EngineSuite) runWithFailedDelete(proven bool) (runFixture, session.Session) {
	s.T().Helper()
	f := s.setupRun()
	f.eng.store = &ttlWriteStore{Store: s.store, blocked: writeDeleted}
	wantErr := errBoom
	if !proven {
		f.provider.FailNext(providertest.MethodList, errBoom)
		wantErr = ErrReclaimIncomplete
	}
	a, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, wantErr)
	cur := s.load(a.Session.ID)
	s.Require().Equal(session.StateReclaiming, cur.State)
	s.Require().True(cur.Started)
	s.Empty(f.provider.Snapshot())
	s.Equal(proven, f.eng.expiries[cur.ID].removed)
	return f, cur
}

func (s *EngineSuite) reopenCapacityStore() {
	s.T().Helper()
	layout, err := session.NewLayout(filepath.Dir(filepath.Dir(s.sessionsDir)), testPool)
	s.Require().NoError(err)
	s.Require().NoError(s.store.Close())
	s.Require().NoError(s.lock.Release())
	lock, err := layout.Lock()
	s.Require().NoError(err)
	s.T().Cleanup(func() { s.NoError(lock.Release()) })
	store, err := session.OpenStore(
		layout.SessionsDir(),
		testPool,
		lock,
		session.Limits{MaxConcurrent: 1},
	)
	s.Require().NoError(err)
	s.T().Cleanup(func() { s.NoError(store.Close()) })
	s.store = store
}
