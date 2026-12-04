package engine

import (
	"bytes"
	"crypto/sha256"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/oklog/ulid/v2"
)

// EndReason is a devsy.session.end_reason value. It is also stored as the
// session reason.
type EndReason string

// End reasons from the audit allow-list.
const (
	EndCompleted   EndReason = "completed"
	EndFailed      EndReason = "failed"
	EndIdle        EndReason = "idle"
	EndTTL         EndReason = "ttl"
	EndJobTimeout  EndReason = "job_timeout"
	EndInterrupted EndReason = "interrupted"
	EndPoolRestart EndReason = "pool_restart"
)

// ReplayExitCode maps a recorded end to its client exit status.
func ReplayExitCode(s session.Session) int {
	if s.ExitCode != nil {
		return *s.ExitCode
	}
	switch EndReason(s.EndReason) {
	case EndJobTimeout:
		return 124
	case EndInterrupted:
		return 130
	default:
		return 1
	}
}

func (r EndReason) valid() bool {
	switch r {
	case EndCompleted, EndFailed, EndIdle, EndTTL, EndJobTimeout, EndInterrupted, EndPoolRestart:
		return true
	default:
		return false
	}
}

// Fail moves a spawning, ready, busy or idle session to failed and records
// session.end first.
func (e *Engine) Fail(id string, reason EndReason) (session.Session, error) {
	return e.end(id, session.StateFailed, reason)
}

// BeginReclaim moves a queued, spawning, ready, busy, idle or failed session
// to reclaiming. A live session records session.end first. A failed session
// already did, so it keeps its reason, ignores reason and records nothing.
func (e *Engine) BeginReclaim(id string, reason EndReason) (session.Session, error) {
	return e.end(id, session.StateReclaiming, reason)
}

func (e *Engine) end(id string, to session.State, reason EndReason) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.endLocked(id, to, reason)
}

func (e *Engine) endLocked(id string, to session.State, reason EndReason) (session.Session, error) {
	return e.endResultLocked(id, to, session.EndResult{Reason: string(reason)})
}

func (e *Engine) endResultLocked(
	id string,
	to session.State,
	result session.EndResult,
) (session.Session, error) {
	cur, err := e.load(id)
	if err != nil {
		return session.Session{}, err
	}
	return e.endLoaded(cur, to, result)
}

func (e *Engine) endLoaded(
	cur session.Session,
	to session.State,
	result session.EndResult,
) (session.Session, error) {
	if !endable(cur.State) || !session.CanTransition(cur.State, to) {
		return session.Session{}, ErrNotEndable
	}
	reason, err := e.recordEnd(cur, result)
	if err != nil {
		e.observeQueuedEnd(cur)
		return session.Session{}, err
	}
	next, err := e.store.Transition(cur.ID, cur.State, to, string(reason))
	if err == nil {
		e.queueExpiry.observe(next)
	} else {
		e.observeQueuedEnd(cur)
	}
	return next, err
}

func (e *Engine) observeQueuedEnd(cur session.Session) {
	if cur.State == session.StateQueued {
		_, _ = e.load(cur.ID)
	}
}

// recordEnd writes session.end for a live session. A failed session already
// did, so it keeps its stored reason and the supplied one is not checked.
func (e *Engine) recordEnd(cur session.Session, result session.EndResult) (EndReason, error) {
	if cur.State == session.StateFailed {
		return EndReason(cur.Reason), nil
	}
	if cur.EndReason != "" {
		result.Reason = cur.EndReason
	} else if saved := e.expiries[cur.ID].outcome; saved.Reason != "" {
		result = saved
	}
	if !EndReason(result.Reason).valid() {
		return "", ErrInvalidEndReason
	}
	e.trackExpiry(cur, result, EndReason(result.Reason) == EndTTL)
	recorded, err := e.store.RecordEndResult(cur.ID, result)
	if err != nil {
		return "", err
	}
	reason := EndReason(recorded.EndReason)
	if !reason.valid() {
		return "", ErrInvalidEndReason
	}
	return reason, e.writeEnd(recorded)
}

// endable excludes orphaned, which can also reach reclaiming but already
// ended, and the terminal states.
func endable(s session.State) bool {
	switch s {
	case session.StateQueued, session.StateSpawning, session.StateReady,
		session.StateBusy, session.StateIdle, session.StateFailed:
		return true
	default:
		return false
	}
}

func (e *Engine) writeEnd(s session.Session) error {
	id, err := endEventID(s)
	if err != nil {
		return err
	}
	return e.writeAudit(audit.Event{
		ID:      id,
		Time:    s.EndedAt,
		Type:    envelope.AuditSessionEnd,
		Session: s.ID,
		Data: map[string]any{
			attrkey.SessionEndReason: s.EndReason,
			attrkey.DurationMS:       max(s.EndedAt.Sub(s.Created).Milliseconds(), 0),
		},
	})
}

func endEventID(s session.Session) (string, error) {
	hash := sha256.Sum256([]byte(s.Pool + "\x00" + s.ID + "\x00" + envelope.AuditSessionEnd))
	id, err := ulid.New(ulid.Timestamp(s.EndedAt), bytes.NewReader(hash[:10]))
	if err != nil {
		return "", err
	}
	return id.String(), nil
}
