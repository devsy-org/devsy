//go:build !windows

package engine

import (
	"bytes"
	"os"

	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestContradictoryStoreIdentityBlocksCachedExpiry() {
	for _, sweep := range []bool{true, false} {
		name := "Shutdown"
		if sweep {
			name = "Sweep"
		}
		s.Run(name, func() { s.checkContradictoryIdentity(sweep) })
	}
}

func (s *EngineSuite) checkContradictoryIdentity(sweep bool) {
	s.SetupTest()
	cur := s.expiredReadyWorkspace()
	other, err := session.NewID(testPool)
	s.Require().NoError(err)
	root, err := os.OpenRoot(s.sessionsDir)
	s.Require().NoError(err)
	s.T().Cleanup(func() { s.NoError(root.Close()) })
	path := cur.ID + ".json"
	raw, err := root.ReadFile(path)
	s.Require().NoError(err)
	s.Require().Contains(string(raw), cur.ID)
	row := bytes.ReplaceAll(raw, []byte(cur.ID), []byte(other))
	s.Require().NoError(root.WriteFile(path, row, 0o600))
	listed, err := s.store.List()
	s.Require().ErrorContains(err, "session record is not valid")
	s.Empty(listed)
	if sweep {
		_, err = s.eng.Sweep(s.T().Context())
	} else {
		err = s.eng.Shutdown(s.T().Context())
	}
	s.Require().ErrorContains(err, "session record is not valid")
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
}

type reloadParityStore struct {
	Store
	listed, loads, allowedLoads int
}

func (s *reloadParityStore) List() ([]session.Session, error) {
	rows, err := s.Store.List()
	if err == nil {
		s.listed += len(rows)
	}
	return rows, err
}

func (s *reloadParityStore) Load(id string) (session.Session, error) {
	s.loads++
	if s.loads > s.allowedLoads {
		return session.Session{}, errBoom
	}
	return s.Store.Load(id)
}

type reloadParityCase struct {
	name         string
	state        session.State
	sweep        bool
	allowedLoads int
	wantLoads    int
}

func (s *EngineSuite) TestReclaimAfterReloadFailureMatchesMain() {
	for _, tc := range []reloadParityCase{
		{"sweep ready", session.StateReady, true, 0, 1},
		{"sweep reclaiming", session.StateReclaiming, true, 0, 1},
		{"sweep end reload", session.StateReady, true, 1, 2},
		{"shutdown ready", session.StateReady, false, 0, 1},
		{"shutdown reclaiming", session.StateReclaiming, false, 0, 0},
	} {
		s.Run(tc.name, func() { s.checkReloadParity(tc) })
	}
}

func (s *EngineSuite) checkReloadParity(tc reloadParityCase) {
	s.SetupTest()
	cur := s.sessionIn(tc.state)
	s.spawnTracked(cur)
	s.eng.trackExpiry(cur, session.EndResult{}, true)
	store := &reloadParityStore{Store: s.store, allowedLoads: tc.allowedLoads}
	s.eng.store = store
	var err error
	if tc.sweep {
		_, err = s.eng.Sweep(s.T().Context())
	} else {
		err = s.eng.Shutdown(s.T().Context())
	}
	s.Equal(1, store.listed)
	s.Equal(tc.wantLoads, store.loads)
	if tc.wantLoads > 0 {
		s.Require().ErrorIs(err, errBoom)
		s.Zero(s.reclaimCalls())
		s.NotEmpty(s.fake.Snapshot())
		return
	}
	s.Require().NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
}
