//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestAFullPoolAdmitsOnceAFinishedJobIsRemoved() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1})
	f := s.setupRun()
	removing, release := make(chan struct{}, 1), make(chan struct{})
	s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			select {
			case removing <- struct{}{}:
				select {
				case <-release:
				case <-ctx.Done():
				}
			default:
			}
		}
	})
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
		firstDone <- err
	}()
	<-removing
	go func() {
		_, err := f.eng.RunWithResult(s.T().Context(), "second-run", completedRunJob)
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		s.Require().FailNow("the second run did not wait for the removal", "%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	s.Require().NoError(<-firstDone)
	s.Require().NoError(<-secondDone)
}

func (s *EngineSuite) TestAFullPoolStillRefusesWhileJobsRun() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1})
	f := s.setupRun()
	started, release := make(chan struct{}), make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		_, err := f.eng.Run(s.T().Context(), runKey, func(context.Context, string) error {
			close(started)
			<-release
			return nil
		})
		firstDone <- err
	}()
	<-started
	_, err := f.eng.RunWithResult(s.T().Context(), "second-run", completedRunJob)
	s.Require().ErrorIs(err, session.ErrPoolFull)
	close(release)
	s.Require().NoError(<-firstDone)
}
