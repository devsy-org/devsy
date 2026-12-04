//go:build !windows

package engine

import (
	"context"
	"sync"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

const (
	writeEndIntent = "end intent"
	writeEndState  = "reclaiming state"
	writeEndSynced = "reclaiming sync"
	writeSyncRead  = "reclaiming sync and reload"
	writeAttempt   = "attempt count"
	writeThenRead  = "end write and reload"
	writeDeleted   = "deleted state"
	readSession    = "session reload"
	listSessions   = "session listing"
	readAndList    = "session reload and listing"
)

type ttlWriteStore struct {
	Store
	blocked         string
	writeTried      bool
	transitionTried bool
}

func (s *ttlWriteStore) Load(id string) (session.Session, error) {
	if s.blocked == readSession || s.blocked == readAndList {
		return session.Session{}, errBoom
	}
	if s.blocked == writeThenRead && s.writeTried {
		return session.Session{}, errBoom
	}
	if s.blocked == writeSyncRead && s.transitionTried {
		return session.Session{}, errBoom
	}
	return s.Store.Load(id)
}

func (s *ttlWriteStore) List() ([]session.Session, error) {
	if s.blocked == listSessions || s.blocked == readAndList {
		return nil, errBoom
	}
	return s.Store.List()
}

func (s *ttlWriteStore) RecordEndResult(
	id string,
	result session.EndResult,
) (session.Session, error) {
	s.writeTried = true
	if s.blocked == writeEndIntent || s.blocked == writeThenRead {
		return session.Session{}, errBoom
	}
	return s.Store.RecordEndResult(id, result)
}

func (s *ttlWriteStore) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	if s.blocked == writeEndState && to == session.StateReclaiming {
		return session.Session{}, errBoom
	}
	if s.blocked == writeDeleted && to == session.StateDeleted {
		return session.Session{}, errBoom
	}
	next, err := s.Store.Transition(id, from, to, reason)
	if err == nil && to == session.StateReclaiming && s.failTransitionSync() {
		s.transitionTried = true
		return session.Session{}, errBoom
	}
	return next, err
}

func (s *ttlWriteStore) CountReclaimAttempt(id string) (session.Session, error) {
	if s.blocked == writeAttempt {
		return session.Session{}, errBoom
	}
	return s.Store.CountReclaimAttempt(id)
}

func (s *ttlWriteStore) failTransitionSync() bool {
	return s.blocked == writeEndSynced || s.blocked == writeSyncRead
}

func (s *EngineSuite) TestRunTTLWaitsForStoreMutationsToSucceed() {
	for _, blocked := range []string{writeEndIntent, writeEndState, writeAttempt, writeThenRead} {
		s.Run(blocked, func() {
			s.SetupTest()
			s.checkRunTTLWriteFailure(blocked)
		})
	}
}

func (s *EngineSuite) TestSweepReclaimsOverTTLAfterEarlierOutcomes() {
	for _, reason := range []EndReason{EndCompleted, EndJobTimeout} {
		s.Run(string(reason), func() {
			s.SetupTest()
			s.checkEarlierEndTTL(reason)
		})
	}
}

func (s *EngineSuite) checkEarlierEndTTL(reason EndReason) {
	cur := s.sessionIn(session.StateBusy)
	s.spawn(cur.ID)
	before, err := s.eng.BeginReclaim(cur.ID, reason)
	s.Require().NoError(err)
	store := &ttlWriteStore{Store: s.store, blocked: writeAttempt}
	s.eng.store, s.eng.ttl = store, time.Minute
	s.now = cur.Created.Add(s.eng.ttl)
	wake, err := s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
	s.Equal(before, s.load(cur.ID))
	store.blocked = ""
	s.now = wake
	_, err = s.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	got := s.load(cur.ID)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(before.EndedAt, got.EndedAt)
	s.assertSingleEnd(got, reason)
}

func (s *EngineSuite) checkRunTTLWriteFailure(blocked string) {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store, blocked: blocked}
	f.eng.store = store
	ctx, cancel := context.WithCancelCause(s.T().Context())
	defer cancel(nil)
	adm, err := f.eng.Run(ctx, runKey, func(job context.Context, id string) error {
		s.NotEmpty(f.provider.Snapshot())
		cancel(errSessionTTL)
		return job.Err()
	})
	s.Require().ErrorIs(err, errBoom)
	s.Require().ErrorIs(err, errSessionTTL)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(f.provider.Snapshot())
	s.now = time.Now().Add(time.Second)
	s.checkTTLWriteRetry(f.eng, store, adm.Session.ID)
}

func (s *EngineSuite) TestSweepTTLWaitsForStoreMutationsToSucceed() {
	for _, blocked := range []string{writeEndIntent, writeEndState, writeAttempt} {
		s.Run(blocked, func() {
			s.SetupTest()
			s.checkSweepTTLWriteFailure(blocked)
		})
	}
}

func (s *EngineSuite) checkSweepTTLWriteFailure(blocked string) {
	cur := s.sessionIn(session.StateReady)
	store := &ttlWriteStore{Store: s.store, blocked: blocked}
	s.eng.ttl, s.eng.store = time.Minute, store
	s.spawnTracked(cur)
	s.now = cur.Created.Add(s.eng.ttl)
	wake, err := s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.Equal(s.now.Add(sweepErrorDelay), wake)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())
	s.now = wake
	s.checkTTLWriteRetry(s.eng, store, cur.ID)
}

func (s *EngineSuite) checkTTLWriteRetry(eng *Engine, store *ttlWriteStore, id string) {
	s.T().Helper()
	ctx := s.T().Context()
	wake, err := eng.Sweep(ctx)
	s.Require().ErrorIs(err, errBoom)
	s.NotZero(wake)
	before := s.load(id)
	store.blocked = ""
	s.now = wake
	if before.EndedAt.IsZero() {
		s.now = before.Created.Add(-time.Hour)
	}
	_, err = eng.Sweep(ctx)
	s.Require().NoError(err)
	s.Equal(1, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
	got := s.load(id)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(1, got.Attempts)
	s.assertSingleEnd(got, EndTTL)
	if !before.EndedAt.IsZero() {
		s.Equal(before.EndedAt, got.EndedAt)
	}
}

func (s *EngineSuite) TestRunKeepsCompletedExitWhenTTLIsObservedLate() {
	f := s.setupRun()
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	adm, err := f.eng.RunWithResult(ctx, runKey, func(context.Context, string) (JobResult, error) {
		code := 7
		expire(errSessionTTL)
		return JobResult{ExitCode: &code}, nil
	})
	s.Require().NoError(err)
	s.Equal(7, ReplayExitCode(adm.Session))
	s.assertSingleEnd(adm.Session, EndCompleted)
}

func (s *EngineSuite) TestRunTTLReclaimsWhenEndTransitionPublishesThenFails() {
	f := s.setupRun()
	f.eng.store = &ttlWriteStore{Store: s.store, blocked: writeEndSynced}
	ctx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	adm, err := f.eng.Run(ctx, runKey, func(job context.Context, _ string) error {
		expire(errSessionTTL)
		return job.Err()
	})
	s.Require().ErrorIs(err, errBoom)
	s.Require().ErrorIs(err, errSessionTTL)
	stored := s.load(adm.Session.ID)
	s.Equal(session.StateReclaiming, stored.State)
	s.Equal(string(EndTTL), stored.EndReason)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(f.provider.Snapshot())

	s.now = stored.Updated.Add(time.Second)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Empty(f.provider.Snapshot())
	s.Equal([]string{stepReclaim, stepClose}, f.channels.log[len(f.channels.log)-2:])
	reclaimed := s.load(stored.ID)
	s.Equal(session.StateDeleted, reclaimed.State)
	s.Equal(stored.EndedAt, reclaimed.EndedAt)
	s.assertSingleEnd(reclaimed, EndTTL)
}

func (s *EngineSuite) TestQueuedTTLDoesNotPromoteAfterAClockRollback() {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store, blocked: writeEndIntent}
	f.eng.store, f.eng.ttl = store, time.Minute
	queued, err := s.store.Admit(runKey)
	s.Require().NoError(err)
	s.now = queued.Session.Created.Add(f.eng.ttl)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.Equal(session.StateQueued, s.load(queued.Session.ID).State)

	store.blocked = ""
	s.now = queued.Session.Created.Add(-time.Hour)
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	s.Require().ErrorIs(err, errSessionTTL)
	s.True(adm.Existing)
	s.Equal(queued.Session.ID, adm.Session.ID)
	s.Equal(session.StateDeleted, adm.Session.State)
	s.NotContains(f.channels.log, stepSpawn)
	s.assertSingleEnd(adm.Session, EndTTL)
}

func (s *EngineSuite) TestTTLReclaimsAfterAnotherWorkspaceSpawns() {
	t := s.T()
	f := s.setupRun()
	eng := f.eng
	eng.provider = f.provider.Fake
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	started := make(chan string, 1)
	runCtx, expire := context.WithCancelCause(t.Context())
	defer expire(nil)
	done := make(chan error, 1)
	go func() {
		_, err := eng.Run(runCtx, runKey, func(ctx context.Context, id string) error {
			started <- id
			<-ctx.Done()
			return ctx.Err()
		})
		done <- err
	}()
	first := <-started
	s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodSpawn {
			close(entered)
			select {
			case <-ctx.Done():
			case <-release:
			}
		}
	})
	secondDone := make(chan error, 1)
	go func() {
		_, err := eng.RunWithResult(t.Context(), "second-run", completedRunJob)
		secondDone <- err
	}()
	<-entered
	expire(errSessionTTL)
	select {
	case err := <-done:
		t.Fatalf("TTL cleanup crossed the other workspace's Spawn: %v", err)
	case <-time.After(125 * time.Millisecond):
	}
	second, err := s.store.LookupKey("second-run")
	require.NoError(t, err)
	require.Equal(t, session.StateSpawning, second.State)
	resume()
	require.ErrorIs(t, <-done, errSessionTTL)
	require.NoError(t, <-secondDone)
	require.Equal(t, session.StateDeleted, s.load(first).State)
}
