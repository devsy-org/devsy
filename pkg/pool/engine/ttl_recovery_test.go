//go:build !windows

package engine

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

const (
	writeEndIntent = "end intent"
	writeEndState  = "reclaiming state"
	writeAttempt   = "attempt count"
)

type ttlWriteStore struct {
	Store
	blocked string
}

func (s *ttlWriteStore) RecordEndResult(
	id string,
	result session.EndResult,
) (session.Session, error) {
	if s.blocked == writeEndIntent {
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
	return s.Store.Transition(id, from, to, reason)
}

func (s *ttlWriteStore) CountReclaimAttempt(id string) (session.Session, error) {
	if s.blocked == writeAttempt {
		return session.Session{}, errBoom
	}
	return s.Store.CountReclaimAttempt(id)
}

func (s *EngineSuite) TestRunTTLReclaimsDespitePersistentWriteFailures() {
	for _, blocked := range []string{writeEndIntent, writeEndState, writeAttempt} {
		s.Run(blocked, func() {
			s.SetupTest()
			s.checkRunTTLWriteFailure(blocked)
		})
	}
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
	s.Empty(f.provider.Snapshot())
	s.Equal([]string{stepReclaim, stepClose}, f.channels.log[len(f.channels.log)-2:])
	s.now = time.Now().Add(time.Second)
	s.checkTTLWriteRetry(f.eng, store, adm.Session.ID)
}

func (s *EngineSuite) TestSweepTTLReclaimsDespitePersistentWriteFailures() {
	for _, blocked := range []string{writeEndIntent, writeEndState, writeAttempt} {
		s.Run(blocked, func() {
			s.SetupTest()
			s.checkSweepTTLWriteFailure(blocked)
		})
	}
}

func (s *EngineSuite) checkSweepTTLWriteFailure(blocked string) {
	cur := s.sessionIn(session.StateReady)
	s.spawn(cur.ID)
	store := &ttlWriteStore{Store: s.store, blocked: blocked}
	s.eng.ttl, s.eng.store = time.Minute, store
	s.now = cur.Created.Add(s.eng.ttl)
	wake, err := s.eng.Sweep(s.T().Context())
	s.Require().ErrorIs(err, errBoom)
	s.Equal(s.now.Add(sweepErrorDelay), wake)
	s.Empty(s.fake.Snapshot())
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

func (s *EngineSuite) TestTTLReclaimsWhileAnotherWorkspaceSpawns() {
	t := s.T()
	f := s.setupRun()
	eng := f.eng
	eng.provider = f.provider.Fake
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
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
	secondDone := make(chan struct{})
	t.Cleanup(func() { <-secondDone })
	go func() {
		defer close(secondDone)
		_, _ = eng.RunWithResult(t.Context(), "second-run", completedRunJob)
	}()
	<-entered
	expire(errSessionTTL)
	select {
	case err := <-done:
		require.ErrorIs(t, err, errSessionTTL)
	case <-time.After(2 * time.Second):
		t.Fatal("TTL cleanup waited for the other workspace to spawn")
	}
	second, err := s.store.LookupKey("second-run")
	require.NoError(t, err)
	require.Equal(t, session.StateSpawning, second.State)
	require.Equal(t, session.StateDeleted, s.load(first).State)
}
