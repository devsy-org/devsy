//go:build !windows

package engine

import (
	"context"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

type sweepInventoryStore struct {
	ttlWriteStore
	afterSnapshot func()
	refresh       func() error
	refreshed     bool
}

func (s *sweepInventoryStore) List() ([]session.Session, error) {
	if s.refreshed {
		if err := s.refresh(); err != nil {
			return nil, err
		}
	}
	rows, err := s.Store.List()
	if after := s.afterSnapshot; after != nil {
		s.afterSnapshot = nil
		after()
		s.refreshed = true
	}
	return rows, err
}

func (s *EngineSuite) TestSweepRechecksInventoryAfterRunEnds() {
	s.Run("row appeared", func() { s.checkSweepInventoryAfterRun(nil) })
	s.Run("refresh failed", func() { s.checkSweepInventoryAfterRun(errBoom) })
}

func (s *EngineSuite) checkSweepInventoryAfterRun(refreshErr error) {
	s.SetupTest()
	f := s.setupRun()
	store := &sweepInventoryStore{
		Store:         s.store,
		blocked:       writeEndIntent,
		afterSnapshot: func() { s.runExpiredAfterSweepSnapshot(f.eng) },
		refresh: func() error {
			if f.eng.mu.TryLock() {
				f.eng.mu.Unlock()
				s.Fail("inventory refreshed without the engine mutex")
			}
			return refreshErr
		},
	}
	f.eng.store = store
	_, err := f.eng.Sweep(s.T().Context())
	s.ErrorIs(err, refreshErr)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
}

func (s *EngineSuite) runExpiredAfterSweepSnapshot(e *Engine) {
	ctx, cancel := context.WithCancelCause(s.T().Context())
	defer cancel(nil)
	adm, err := e.Run(ctx, runKey, func(job context.Context, _ string) error {
		cancel(errSessionTTL)
		return job.Err()
	})
	s.Require().ErrorIs(err, errBoom)
	s.Require().ErrorIs(err, errSessionTTL)
	s.Require().True(e.expiries[adm.Session.ID].expired)
	s.Require().False(e.runOwners[adm.Session.ID])
	s.Require().Equal(session.StateBusy, s.load(adm.Session.ID).State)
	s.Require().Zero(s.reclaimCalls())
}
