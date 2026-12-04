//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestCanceledShutdownKeepsPendingReclaims() {
	cur := s.sessionIn(session.StateReclaiming)
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	err := s.eng.Shutdown(ctx)
	s.ErrorIs(err, context.Canceled)
	s.ErrorIs(err, ErrReclaimIncomplete)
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
	s.ErrorIs(eng.Shutdown(s.T().Context()), ErrForeignPool)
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
	s.ErrorIs(err, ErrForeignPool)
	s.Empty(s.events())
}

func (s *EngineSuite) TestStartRunRefusesBeforeShutdownTakesLock() {
	f := s.setupRun()
	f.eng.stopRequested = func() bool { return true }
	_, err := f.eng.Run(s.T().Context(), runKey, func(context.Context, string) error {
		s.Fail("job ran while stopping")
		return nil
	})
	s.ErrorIs(err, ErrShuttingDown)
	s.Empty(s.states())
	s.Empty(f.channels.log)
}

func (s *EngineSuite) TestShutdownStopsStartupBeforeReclaim() {
	f := s.setupRun()
	spawning, canceled := make(chan string, 1), make(chan struct{})
	f.provider.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodSpawn {
			spawning <- call.Session
			<-ctx.Done()
			close(canceled)
		}
	})
	ctx, stop := context.WithTimeout(s.T().Context(), 3*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := f.eng.RunWithResult(ctx, runKey, unexpectedRunJob)
		done <- err
	}()
	id := <-spawning
	_, err := f.eng.BeginReclaim(id, EndInterrupted)
	s.Require().ErrorIs(err, ErrHasOwner)
	s.Equal(session.StateSpawning, s.load(id).State)

	s.Require().NoError(f.eng.Shutdown(ctx))
	<-canceled
	s.Require().ErrorIs(<-done, ErrShuttingDown)
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Empty(f.eng.openChannels)
	s.Empty(f.provider.Snapshot())
}

func (s *EngineSuite) TestShutdownReclaimsOtherSessionsWhileStartupIsStuck() {
	f := s.setupRun()
	other := s.sessionIn(session.StateBusy)
	s.spawn(other.ID)
	starting, release := make(chan string, 1), make(chan struct{})
	done := make(chan struct{})
	defer func() {
		close(release)
		<-done
	}()
	f.provider.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodSpawn {
			starting <- call.Session
			<-release
		}
	})
	go func() {
		defer close(done)
		_, _ = f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	}()
	id := <-starting
	ctx, cancel := context.WithTimeout(s.T().Context(), time.Second)
	defer cancel()
	err := f.eng.Shutdown(ctx)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(session.StateDeleted, s.load(other.ID).State)
	s.Empty(f.provider.Snapshot())
	s.Equal(session.StateSpawning, s.load(id).State)
}
