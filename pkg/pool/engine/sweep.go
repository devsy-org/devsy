package engine

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

// Sweep ends a queued session whose end was recorded but not finished, and
// gives every reclaiming and orphaned session one reclaim attempt if it is
// due. It returns the earliest time another attempt falls due, or the zero
// time when none waits. An incomplete attempt, one not yet due and a session
// another caller already moved on from (a stale listing) are normal; an
// audit, store or context error stops the pass, and a context canceled during
// the pass is returned even when every attempt looked normal.
func (e *Engine) Sweep(ctx context.Context) (time.Time, error) {
	sessions, err := e.store.List()
	if err != nil {
		return time.Time{}, err
	}
	var next time.Time
	for _, s := range sessions {
		got, err := e.sweepSession(ctx, s)
		switch {
		case waiting(err),
			err == nil && s.State == session.StateQueued && got.State == session.StateReclaiming:
			next = earliest(next, Due(got))
		case err == nil, errors.Is(err, ErrNotReclaimable), errors.Is(err, ErrNotEndable):
		default:
			return next, err
		}
	}
	return next, ctx.Err()
}

func (e *Engine) sweepSession(ctx context.Context, s session.Session) (session.Session, error) {
	switch {
	case s.State == session.StateReclaiming, s.State == session.StateOrphaned:
		return e.Reclaim(ctx, s.ID)
	case s.State != session.StateQueued || s.EndReason == "":
		return session.Session{}, nil
	}
	if err := ctx.Err(); err != nil {
		return session.Session{}, err
	}
	return e.BeginReclaim(s.ID, EndReason(s.EndReason))
}

func waiting(err error) bool {
	return errors.Is(err, ErrNotDue) || errors.Is(err, ErrReclaimIncomplete)
}

func earliest(a, b time.Time) time.Time {
	if a.IsZero() || b.Before(a) {
		return b
	}
	return a
}
