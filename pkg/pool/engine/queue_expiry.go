package engine

import (
	"slices"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

type queueExpiry struct {
	marks  map[string]bool
	cutoff time.Time
	limit  int
}

func (q *queueExpiry) mark(cur session.Session) {
	if !promotable(cur) || q.marks[cur.ID] {
		return
	}
	if len(q.marks) < q.limit {
		q.marks[cur.ID] = true
	} else if cur.Created.After(q.cutoff) {
		q.cutoff = cur.Created
	}
}

func (q *queueExpiry) expired(cur session.Session) bool {
	return q.marks[cur.ID] || !q.cutoff.IsZero() && !cur.Created.After(q.cutoff)
}

func (q *queueExpiry) observe(cur session.Session) {
	if !promotable(cur) {
		delete(q.marks, cur.ID)
	}
}

func (e *Engine) refreshQueueFence() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	q := &e.queueExpiry
	if q.cutoff.IsZero() || e.isStopping() {
		return nil
	}
	all, err := e.store.List()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(all, func(cur session.Session) bool {
		return promotable(cur) && q.expired(cur)
	}) {
		q.cutoff = time.Time{}
	}
	return nil
}

func promotable(cur session.Session) bool {
	return cur.State == session.StateQueued && cur.EndReason == ""
}
