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
	deadline time.Time
	outcome  session.EndResult
	retry    expiryRetry
	expired  bool
	removed  bool
}

func (x sessionExpiry) due(now time.Time) bool {
	return x.expired || (!x.deadline.IsZero() && !x.deadline.After(now))
}

func (e *Engine) reserveExpiry(cur session.Session) error {
	if !session.OwnsID(e.pool, cur.ID) || cur.Pool != e.pool {
		return ErrForeignPool
	}
	if len(e.expiries) >= e.runtimeLimit {
		return session.ErrPoolFull
	}
	x := sessionExpiry{}
	if e.ttl > 0 {
		x.deadline = cur.Created.Add(e.ttl)
	}
	e.expiries[cur.ID] = x
	return nil
}

func (e *Engine) trackExpiry(cur session.Session, result session.EndResult, expired bool) {
	x, ok := e.expiries[cur.ID]
	if !ok || cur.Pool != e.pool {
		return
	}
	x.observe(cur, result, expired)
	e.expiries[cur.ID] = x
}

func (x *sessionExpiry) observe(cur session.Session, result session.EndResult, expired bool) {
	x.expired = x.expired || expired || EndReason(cur.EndReason) == EndTTL
	x.retry.observe(cur)
	if x.outcome.Reason == "" {
		x.outcome = copyEndResult(result)
	}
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
	return e.reclaimExpiryAttempt(ctx, cur, remove)
}

func (e *Engine) reclaimExpiryAttempt(
	ctx context.Context,
	cur session.Session,
	remove resourceRemover,
) error {
	out, err := remove(ctx, cur.ID)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), out.closeErr, err)
	}
	return errors.Join(err, out.closeErr, incompleteReclaim(out), e.auditReclaim(cur, out))
}

func (e *Engine) reclaimObservedExpiry(
	ctx context.Context,
	cur session.Session,
	remove resourceRemover,
) error {
	if _, tracked := e.expiries[cur.ID]; tracked {
		return e.reclaimExpired(ctx, cur.ID, remove)
	}
	if ctx.Err() != nil || !mayHaveWorkspace(cur) || !e.rowExpired(cur) {
		return ctx.Err()
	}
	cur.Attempts++
	return e.reclaimExpiryAttempt(ctx, cur, remove)
}

func mayHaveWorkspace(cur session.Session) bool {
	return cur.Started ||
		(cur.Seq == 0 && cur.State != session.StateQueued && cur.State != session.StateDeleted)
}

func (e *Engine) rowExpired(cur session.Session) bool {
	return EndReason(cur.EndReason) == EndTTL ||
		(e.ttl > 0 && !cur.Created.Add(e.ttl).After(e.now()))
}

func (e *Engine) needsExpiryReclaim(id string) bool {
	x, ok := e.expiries[id]
	return ok && !x.removed && e.latchExpiry(id)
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
	e.queueExpiry.observe(cur)
	if e.expiries[cur.ID].removed {
		delete(e.expiries, cur.ID)
	}
}
