//go:build !windows

package engine

import (
	"context"

	"github.com/devsy-org/devsy/internal/pool/session"
)

type sweepInventoryStore struct {
	ttlWriteStore
	afterSnapshot func()
}

func (s *sweepInventoryStore) List() ([]session.Session, error) {
	rows, err := s.Store.List()
	if after := s.afterSnapshot; after != nil {
		s.afterSnapshot = nil
		after()
	}
	return rows, err
}

func (s *EngineSuite) TestSweepWaitsForNextInventoryAfterRunEnds() {
	f := s.setupRun()
	store := &sweepInventoryStore{
		Store:         s.store,
		blocked:       writeEndIntent,
		afterSnapshot: func() { s.runExpiredAfterSweepSnapshot(f.eng) },
	}
	f.eng.store = store
	_, err := f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
	store.blocked = ""
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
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
