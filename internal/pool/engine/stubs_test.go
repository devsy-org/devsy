package engine

import (
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type nilStore struct{}

func (nilStore) RememberRemoval(session.Session) {}

func (nilStore) Limits() session.Limits { return session.Limits{MaxConcurrent: 1} }

func (nilStore) Admit(string) (session.Admission, error) { return session.Admission{}, nil }

func (nilStore) Promote() (session.Session, bool, error) { return session.Session{}, false, nil }

func (nilStore) Load(string) (session.Session, error) { return session.Session{}, nil }

func (nilStore) List() ([]session.Session, error) { return nil, nil }

func (nilStore) RecordEndResult(string, session.EndResult) (session.Session, error) {
	return session.Session{}, nil
}

func (nilStore) Transition(string, session.State, session.State, string) (session.Session, error) {
	return session.Session{}, nil
}

func (nilStore) CountReclaimAttempt(string) (session.Session, error) {
	return session.Session{}, nil
}

type nilAuditor struct{}

func (nilAuditor) Write(audit.Event) error { return nil }
