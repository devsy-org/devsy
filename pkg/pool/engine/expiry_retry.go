package engine

import (
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

type expiryRetry struct {
	updated  time.Time
	attempts int
	state    session.State
}

func (r *expiryRetry) observe(cur session.Session) {
	newer := cur.Attempts > r.attempts || cur.Attempts == r.attempts && cur.Updated.After(r.updated)
	if reclaimPending(cur.State) && newer {
		*r = expiryRetry{updated: cur.Updated, attempts: cur.Attempts, state: cur.State}
	}
}

func (r *expiryRetry) count(id string, now time.Time) session.Session {
	r.updated = now
	r.attempts++
	return session.Session{ID: id, State: r.state, Attempts: r.attempts}
}

func (r expiryRetry) wake(now time.Time) time.Time {
	if r.attempts == 0 || r.updated.After(now) {
		return time.Time{}
	}
	due := r.updated.Add(Backoff(r.attempts))
	if due.After(now) {
		return due
	}
	return time.Time{}
}
