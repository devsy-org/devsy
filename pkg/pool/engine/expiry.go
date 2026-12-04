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
	retry     expiryRetry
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
	if e.dropUnstartedExpiry(cur) {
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
	x.workspace = x.workspace || cur.State != session.StateQueued
	x.retry.observe(cur)
	if x.outcome.Reason == "" {
		x.outcome = copyEndResult(result)
	}
}

func (e *Engine) dropUnstartedExpiry(cur session.Session) bool {
	// Legacy rows do not reliably record whether promotion happened.
	if cur.Seq == 0 || cur.Started ||
		(!reclaimPending(cur.State) && cur.State != session.StateDeleted) {
		return false
	}
	delete(e.expiries, cur.ID)
	return true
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
	if ctx.Err() != nil || !e.needsExpiryReclaim(id) {
		return ctx.Err()
	}
	x := e.expiries[id]
	now := e.now()
	if !e.stopping && !x.retry.wake(now).IsZero() {
		return nil
	}
	cur := x.retry.count(id, now)
	e.expiries[id] = x
	out, err := remove(ctx, id)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), out.closeErr, err)
	}
	return errors.Join(err, out.closeErr, incompleteReclaim(out), e.auditReclaim(cur, out))
}

func (e *Engine) needsExpiryReclaim(id string) bool {
	x := e.expiries[id]
	return x.workspace && !x.removed && e.latchExpiry(id)
}

func (e *Engine) latchExpiry(id string) bool {
	x := e.expiries[id]
	if !x.expired && x.due(e.now()) {
		x.expired = true
		e.expiries[id] = x
	}
	return x.expired
}

type expiryPass struct {
	handled map[string]bool
	remove  resourceRemover
	sweep   bool
}

func (e *Engine) retryExpired(ctx context.Context, pass expiryPass) (time.Time, error) {
	var next time.Time
	var err error
	for _, id := range slices.Sorted(maps.Keys(e.expiries)) {
		if ctx.Err() != nil || (pass.sweep && e.isStopping()) {
			break
		}
		if !pass.handled[id] && !e.runOwners[id] && !e.sweeps(id) {
			wake, retryErr := e.retryOneExpiry(ctx, id, pass)
			next = earliest(next, wake)
			err = errors.Join(err, retryErr)
		}
	}
	return next, errors.Join(err, ctx.Err())
}

func (e *Engine) retryOneExpiry(
	ctx context.Context,
	id string,
	pass expiryPass,
) (time.Time, error) {
	if !e.needsExpiryReclaim(id) {
		return time.Time{}, nil
	}
	if wake := e.expiries[id].retry.wake(e.now()); pass.sweep && !wake.IsZero() {
		return wake, nil
	}
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	err := e.reclaimExpired(ctx, id, pass.remove)
	if errors.Is(err, ErrReclaimIncomplete) && pass.sweep {
		return e.expiries[id].retry.wake(e.now()), err
	}
	return time.Time{}, err
}

func (e *Engine) confirmExpiryRemoval(id string) {
	if x, ok := e.expiries[id]; ok {
		x.removed = true
		e.expiries[id] = x
	}
}

func (e *Engine) forgetDeletedExpiry(cur session.Session) {
	if e.expiries[cur.ID].removed {
		delete(e.expiries, cur.ID)
		return
	}
	e.dropUnstartedExpiry(cur)
}
