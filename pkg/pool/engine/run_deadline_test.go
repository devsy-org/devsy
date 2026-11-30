//go:build !windows

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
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
