//go:build !windows

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestRunJobPanicEndsTheSessionAsFailed() {
	f := s.setupRun()
	var id string
	var states []session.State
	var callsBeforePanic int
	_, err := f.eng.RunObserved(
		s.T().Context(), runKey,
		func(_ context.Context, sid string) (JobResult, error) {
			id = sid
			callsBeforePanic = len(states)
			panic("job exploded")
		},
		func(adm session.Admission, _ bool) {
			states = append(states, adm.Session.State)
		},
	)
	s.Require().ErrorIs(err, ErrRunPanic)
	s.NotContains(err.Error(), "job exploded")
	s.Positive(callsBeforePanic)
	s.Len(states, callsBeforePanic)
	got := s.load(id)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(string(EndFailed), got.EndReason)
	s.Empty(s.fake.Snapshot())
	s.Equal(1, f.auditor.endWrites)
}

func (s *EngineSuite) TestRunJobPanicKeepsAnOutcomeAlreadyRecorded() {
	f := s.setupRun()
	code := 7
	var id string
	_, err := f.eng.RunWithResult(
		s.T().Context(), runKey,
		func(_ context.Context, sid string) (JobResult, error) {
			id = sid
			_, err := s.store.RecordEndResult(
				sid, session.EndResult{Reason: string(EndCompleted), ExitCode: &code},
			)
			s.Require().NoError(err)
			panic("late failure")
		},
	)
	s.Require().ErrorIs(err, ErrRunPanic)
	got := s.load(id)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(string(EndCompleted), got.EndReason)
	s.Require().NotNil(got.ExitCode)
	s.Equal(code, *got.ExitCode)
}

func (s *EngineSuite) TestSpawnDeadlineAfterReadyAuditFailsStartup() {
	parent := s.T()
	synctest.Test(parent, func(t *testing.T) {
		s.SetT(t)
		defer s.SetT(parent)
		f := s.setupRun()
		f.eng.spawnTimeout = time.Minute
		f.eng.auditor = auditFunc(func(ev audit.Event) error {
			if ev.Type == envelope.AuditSessionReady {
				time.Sleep(2 * time.Minute)
			}
			return f.auditor.Write(ev)
		})
		adm, err := f.eng.Run(t.Context(), runKey, func(context.Context, string) error {
			t.Error("job started after spawn deadline")
			return nil
		})
		s.Require().ErrorIs(err, ErrSpawnTimeout)
		s.Equal(string(EndFailed), adm.Session.EndReason)
		s.Equal(session.StateDeleted, adm.Session.State)
		s.Empty(f.provider.Snapshot())
	})
}

func (s *EngineSuite) TestRunCompletedWhileStoppingKeepsItsExitCode() {
	f := s.setupRun()
	code := 7
	var id string
	adm, err := f.eng.RunWithResult(
		s.T().Context(), runKey,
		func(_ context.Context, sid string) (JobResult, error) {
			id = sid
			f.eng.stopRequested = func() bool { return true }
			return JobResult{ExitCode: &code}, nil
		},
	)
	s.Require().ErrorIs(err, ErrShuttingDown)
	s.Equal(id, adm.Session.ID)
	got := s.load(id)
	s.Equal(session.StateBusy, got.State)
	s.Equal(string(EndCompleted), got.EndReason)
	s.Require().NotNil(got.ExitCode)
	s.Equal(code, *got.ExitCode)
	s.NotEmpty(s.fake.Snapshot())

	s.Require().NoError(f.eng.Shutdown(s.T().Context()))
	got = s.load(id)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(string(EndCompleted), got.EndReason)
	s.Require().NotNil(got.ExitCode)
	s.Equal(code, *got.ExitCode)
	s.Empty(s.fake.Snapshot())
	ends := 0
	for _, ev := range s.events() {
		if ev.Type == envelope.AuditSessionEnd && ev.Session == id {
			ends++
			s.Equal(string(EndCompleted), ev.Data[attrkey.SessionEndReason])
		}
	}
	s.Equal(1, ends)
}

func (s *EngineSuite) TestRunFailedWhileStoppingRecordsFailureOnce() {
	f := s.setupRun()
	var id string
	_, err := f.eng.Run(s.T().Context(), runKey, func(_ context.Context, sid string) error {
		id = sid
		f.eng.stopRequested = func() bool { return true }
		return errBoom
	})
	s.Require().ErrorIs(err, ErrShuttingDown)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(string(EndFailed), s.load(id).EndReason)
	s.Require().NoError(f.eng.Shutdown(s.T().Context()))
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Equal(string(EndFailed), s.load(id).EndReason)
}
