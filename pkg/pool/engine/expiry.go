package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

// Keep verified expiry independent of store access and recorded job outcomes.
type sessionExpiry struct {
	deadline  time.Time
	outcome   session.EndResult
	expired   bool
	workspace bool
	removed   bool
}

func (x sessionExpiry) due(now time.Time) bool {
	return x.expired || (!x.deadline.IsZero() && !x.deadline.After(now))
}

func (e *Engine) trackExpiry(cur session.Session, result session.EndResult, expired bool) {
	if !session.OwnsID(e.pool, cur.ID) || cur.Pool != e.pool {
		return
	}
	x := e.expiries[cur.ID]
	x.deadline = e.expiryDeadline(cur, x.deadline)
	x.observe(cur, result, expired)
	if x.expired || !x.deadline.IsZero() {
		e.expiries[cur.ID] = x
	}
}

func (x *sessionExpiry) observe(cur session.Session, result session.EndResult, expired bool) {
	x.expired = x.expired || expired || EndReason(cur.EndReason) == EndTTL
	x.workspace = x.workspace || cur.Started
	if x.outcome.Reason == "" {
		x.outcome = copyEndResult(result)
	}
}

func (e *Engine) expiryDeadline(cur session.Session, deadline time.Time) time.Time {
	if !deadline.IsZero() || e.ttl <= 0 {
		return deadline
	}
	return cur.Created.Add(e.ttl)
}

func copyEndResult(result session.EndResult) session.EndResult {
	if result.ExitCode != nil {
		code := *result.ExitCode
		result.ExitCode = &code
	}
	return result
}

func (e *Engine) reclaimExpired(ctx context.Context, id string, remove resourceRemover) error {
	x := e.expiries[id]
	if ctx.Err() != nil || !x.workspace || x.removed || !e.latchExpiry(id) {
		return ctx.Err()
	}
	return reclaimWithoutBookkeeping(ctx, id, remove)
}

func (e *Engine) latchExpiry(id string) bool {
	x := e.expiries[id]
	if !x.expired && x.due(e.now()) {
		x.expired = true
		e.expiries[id] = x
	}
	return x.expired
}

func (e *Engine) retryExpired(
	ctx context.Context, attempted map[string]bool, remove resourceRemover,
) error {
	var err error
	for _, id := range slices.Sorted(maps.Keys(e.expiries)) {
		if ctx.Err() != nil {
			break
		}
		if !attempted[id] && !e.runOwners[id] && !e.sweeps(id) {
			err = errors.Join(err, e.retryOneExpiry(ctx, id, remove))
		}
	}
	return errors.Join(err, ctx.Err())
}

func (e *Engine) retryOneExpiry(ctx context.Context, id string, remove resourceRemover) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	return e.reclaimExpired(ctx, id, remove)
}

func (e *Engine) confirmExpiryRemoval(id string) {
	if x, ok := e.expiries[id]; ok {
		x.removed = true
		e.expiries[id] = x
	}
}

func (e *Engine) forgetDeletedExpiry(cur session.Session) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cur.Pool == e.pool && e.expiries[cur.ID].removed {
		delete(e.expiries, cur.ID)
	}
}
