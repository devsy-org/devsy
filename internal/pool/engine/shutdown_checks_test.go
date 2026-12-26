//go:build !windows

package engine

import (
	"context"

	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestCanceledShutdownKeepsPendingReclaims() {
	cur := s.sessionIn(session.StateReclaiming)
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	err := s.eng.Shutdown(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Zero(s.load(cur.ID).Attempts)
	s.Zero(s.reclaimCalls())
}

type foreignListing struct{ Store }

func (f foreignListing) List() ([]session.Session, error) {
	all, err := f.Store.List()
	for i := range all {
		all[i].Pool = otherPool
	}
	return all, err
}

func (s *EngineSuite) TestShutdownRefusesForeignReclaimingSession() {
	cur := s.sessionIn(session.StateReclaiming)
	eng := s.build(foreignListing{s.store})
	s.Require().ErrorIs(eng.Shutdown(s.T().Context()), ErrForeignPool)
	s.Equal(cur, s.load(cur.ID))
	s.Zero(s.reclaimCalls())
}

type foreignAdmission struct{ Store }

func (foreignAdmission) Admit(string) (session.Admission, error) {
	return session.Admission{
		Session:  session.Session{Pool: otherPool, State: session.StateDeleted},
		Existing: true,
	}, nil
}

func (s *EngineSuite) TestRunRefusesForeignAdmission() {
	f := s.setupRun()
	f.eng.store = foreignAdmission{s.store}
	_, err := f.eng.Run(s.T().Context(), runKey, func(context.Context, string) error {
		s.Fail("foreign job ran")
		return nil
	})
	s.Require().ErrorIs(err, ErrForeignPool)
	s.Empty(s.events())
}

func (s *EngineSuite) TestStartRunRefusesBeforeShutdownTakesLock() {
	f := s.setupRun()
	f.eng.stopRequested = func() bool { return true }
	_, err := f.eng.Run(s.T().Context(), runKey, func(context.Context, string) error {
		s.Fail("job ran while stopping")
		return nil
	})
	s.Require().ErrorIs(err, ErrShuttingDown)
	s.Empty(s.states())
	s.Empty(f.channels.log)
}
