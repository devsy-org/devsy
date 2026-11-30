//go:build !windows

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestSpawnDeadlineCoversBuildingTheSpec() {
	parent := s.T()
	synctest.Test(parent, func(t *testing.T) {
		s.SetT(t)
		defer s.SetT(parent)
		f := s.setupRun()
		f.eng.spawnTimeout = time.Minute
		build := f.eng.spawnSpec
		f.eng.spawnSpec = func(cur session.Session) provider.Spec {
			time.Sleep(2 * time.Minute)
			return build(cur)
		}
		adm, err := f.eng.Run(t.Context(), runKey, func(context.Context, string) error {
			t.Error("job started after spawn deadline")
			return nil
		})
		s.ErrorIs(err, ErrSpawnTimeout)
		s.Equal(string(EndFailed), adm.Session.EndReason)
		s.Equal(session.StateDeleted, adm.Session.State)
		s.Empty(f.provider.Snapshot())
	})
}

func (s *EngineSuite) TestSpawnDeadlineEndsAndReclaimsWithoutRunningJob() {
	parent := s.T()
	synctest.Test(parent, func(t *testing.T) {
		s.SetT(t)
		defer s.SetT(parent)
		f := s.setupRun()
		f.eng.spawnTimeout = time.Minute
		f.provider.wait = func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		}
		start := time.Now()
		adm, err := f.eng.Run(t.Context(), runKey, func(context.Context, string) error {
			t.Error("job started after spawn deadline")
			return nil
		})
		s.ErrorIs(err, ErrSpawnTimeout)
		s.Equal(time.Minute, time.Since(start))
		s.Equal(string(EndFailed), adm.Session.EndReason)
		s.Equal(session.StateDeleted, adm.Session.State)
		s.Empty(f.provider.Snapshot())
	})
}

const runInterruptCase = "interrupt"

func (s *EngineSuite) TestPoolReclaimsAfterExecStopsWaiting() {
	for _, label := range []string{"cancel", "timeout", runInterruptCase} {
		s.Run(label, func() {
			s.SetupTest()
			s.checkExecReclaim(label)
		})
	}
}

func (s *EngineSuite) checkExecReclaim(mode string) {
	f := s.setupRun()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	var states []session.State
	f.provider.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			s.True(f.provider.Started(testPool, call.Session))
			s.Equal(session.StateReclaiming, s.load(call.Session).State)
		}
	})
	adm, err := f.eng.RunObserved(
		ctx,
		runKey,
		func(_ context.Context, id string) (JobResult, error) {
			switch mode {
			case "timeout":
				return JobResult{TimedOut: true}, nil
			case runInterruptCase:
				_, err := f.eng.Interrupt(ctx, id)
				s.Require().NoError(err)
			default:
				cancel()
			}
			return JobResult{}, ctx.Err()
		},
		func(adm session.Admission, _ bool) { states = append(states, adm.Session.State) },
	)
	if mode == runInterruptCase {
		s.ErrorIs(err, ErrNotEndable)
		adm.Session = s.load(adm.Session.ID)
	} else {
		s.Contains(states, session.StateReclaiming)
	}
	s.Equal(session.StateDeleted, adm.Session.State)
	s.False(f.provider.Started(testPool, adm.Session.ID))
	s.Empty(f.provider.Snapshot())
	s.True(slices.ContainsFunc(f.provider.Calls(), func(call providertest.Call) bool {
		return call.Method == providertest.MethodReclaim
	}))
}
