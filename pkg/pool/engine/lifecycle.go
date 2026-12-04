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
	if e.queueExpiry.expired(cur) || e.expiries[cur.ID].expired {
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
	if reason := e.recordedSweepReason(cur); reason != "" {
		return reason, time.Time{}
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

func (e *Engine) recordedSweepReason(cur session.Session) EndReason {
	if cur.EndReason != "" {
		return EndReason(cur.EndReason)
	}
	if e.expiries[cur.ID].expired || (promotable(cur) && e.queueExpiry.expired(cur)) {
		return EndTTL
	}
	return ""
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
	switch {
	case errors.Is(err, ErrForeignPool), errors.Is(err, ErrNotEndable):
		return err
	case e.needsExpiryReclaim(id):
		return errors.Join(err, e.reclaimExpired(ctx, id, remove))
	case errors.Is(err, ErrAuditFailed):
		return errors.Join(err, reclaimWithoutBookkeeping(ctx, id, remove))
	default:
		return err
	}
}
