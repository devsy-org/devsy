//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *EngineSuite) TestExpiredWorkspaceReclaimsAcrossStoreOutages() {
	for _, blocked := range []string{
		writeEndIntent, writeEndState, writeEndSynced, writeAttempt, writeDeleted,
		writeThenRead, readSession, listSessions, readAndList,
	} {
		s.Run(blocked, func() {
			s.SetupTest()
			s.checkExpiredWorkspaceOutage(blocked)
		})
	}
}

func (s *EngineSuite) checkExpiredWorkspaceOutage(blocked string) {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store}
	f.eng.store = store
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	f.provider.FailNext(providertest.MethodReclaim, errBoom)
	adm, err := f.eng.RunWithResult(ctx, runKey, func(context.Context, string) (JobResult, error) {
		store.blocked = blocked
		expire(errSessionTTL)
		code := 7
		return JobResult{ExitCode: &code}, nil
	})
	s.Require().Error(err)
	s.Require().NotEmpty(adm.Session.ID)
	for range 2 {
		s.now = s.now.Add(sweepErrorDelay + time.Second)
		_, _ = f.eng.Sweep(s.T().Context())
	}
	if blocked == listSessions || blocked == readAndList || blocked == readSession ||
		blocked == writeThenRead {
		s.NotEmpty(f.provider.Snapshot(), "failed reads prohibit cached cleanup")
	} else {
		s.Empty(f.provider.Snapshot(), "cleanup cannot depend on row bookkeeping succeeding")
		s.Empty(f.eng.openChannels)
	}

	store.blocked = ""
	s.now = s.now.Add(sweepErrorDelay + time.Second)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	stored := s.load(adm.Session.ID)
	s.Equal(session.StateDeleted, stored.State)
	s.Equal(7, ReplayExitCode(stored))
	s.assertSingleEnd(stored, EndCompleted)
}

func (s *EngineSuite) TestShutdownKeepsRememberedExpiryWhenInventoryFails() {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store}
	f.eng.store = store
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	f.provider.FailNext(providertest.MethodReclaim, errBoom)
	_, err := f.eng.Run(ctx, runKey, func(job context.Context, _ string) error {
		expire(errSessionTTL)
		return job.Err()
	})
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Require().NotEmpty(f.provider.Snapshot())
	store.blocked = readAndList
	s.Require().ErrorIs(f.eng.Shutdown(s.T().Context()), errBoom)
	s.Equal(1, s.reclaimCalls())
	s.NotEmpty(f.provider.Snapshot())
	s.NotEmpty(f.eng.openChannels)
}

func (s *EngineSuite) TestSweepTracksDeadlineWhenJobEndsBeforeTTLAndStoreGoesOffline() {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store}
	f.eng.store, f.eng.ttl = store, time.Minute
	f.provider.SetError(providertest.MethodReclaim, errBoom)
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Require().NotEmpty(f.provider.Snapshot())

	store.blocked = readSession
	deadline := adm.Session.Created.Add(f.eng.ttl)
	s.now = deadline.Add(-time.Nanosecond)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.NotErrorIs(err, ErrReclaimIncomplete)
	s.NotEmpty(f.provider.Snapshot())

	s.now = deadline
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.NotEmpty(f.provider.Snapshot())

	s.now = deadline.Add(-time.Second)
	store.blocked = ""
	f.provider.SetError(providertest.MethodReclaim, nil)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Empty(f.provider.Snapshot())
	s.Empty(f.eng.openChannels)
}
