package engine

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

var errSessionTTL = errors.New("pool session TTL expired")

func (e *Engine) runContext(
	ctx context.Context, cur session.Session,
) (context.Context, context.CancelFunc) {
	if e.pendingTTL[cur.ID] != "" {
		return context.WithTimeoutCause(ctx, 0, errSessionTTL)
	}
	if e.ttl <= 0 {
		return ctx, nil
	}
	return context.WithTimeoutCause(ctx, cur.Created.Add(e.ttl).Sub(e.now()), errSessionTTL)
}

func (e *Engine) sweepDeadline(cur session.Session, now time.Time) (EndReason, time.Time) {
	if !endable(cur.State) {
		return "", time.Time{}
	}
	if cur.EndReason != "" {
		return EndReason(cur.EndReason), time.Time{}
	}
	if e.pendingTTL[cur.ID] != "" {
		return EndTTL, time.Time{}
	}
	reason, deadline := e.lifecycleDeadline(cur)
	if !deadline.IsZero() && !deadline.After(now) {
		return reason, time.Time{}
	}
	switch cur.State {
	case session.StateQueued:
		return "", deadline
	case session.StateReady, session.StateIdle:
		if !deadline.IsZero() {
			return "", deadline
		}
	}
	return EndInterrupted, time.Time{}
}

func (e *Engine) lifecycleDeadline(cur session.Session) (EndReason, time.Time) {
	var ttlAt time.Time
	if e.ttl > 0 {
		ttlAt = cur.Created.Add(e.ttl)
	}
	if e.idleTimeout > 0 && (cur.State == session.StateReady || cur.State == session.StateIdle) {
		idleAt := cur.Updated.Add(e.idleTimeout)
		if ttlAt.IsZero() || idleAt.Before(ttlAt) {
			return EndIdle, idleAt
		}
	}
	return EndTTL, ttlAt
}

func (e *Engine) cleanupEndError(
	ctx context.Context, id string, err error, remove resourceRemover,
) error {
	if e.endErrorNeedsCleanup(id, err) {
		return errors.Join(err, reclaimWithoutBookkeeping(ctx, id, remove))
	}
	return err
}

func (e *Engine) endErrorNeedsCleanup(id string, err error) bool {
	if err == nil || errors.Is(err, ErrForeignPool) || errors.Is(err, ErrNotEndable) {
		return false
	}
	state := e.pendingTTL[id]
	return errors.Is(err, ErrAuditFailed) || (state != "" && state != session.StateQueued)
}

func (e *Engine) rememberTTL(cur session.Session, reason EndReason) {
	if reason == EndTTL && cur.Pool == e.pool && cur.ID != "" {
		e.pendingTTL[cur.ID] = cur.State
	}
}

func (e *Engine) ttlExpired(cur session.Session) bool {
	return e.pendingTTL[cur.ID] != "" || EndReason(cur.EndReason) == EndTTL ||
		(e.ttl > 0 && !cur.Created.Add(e.ttl).After(e.now()))
}
