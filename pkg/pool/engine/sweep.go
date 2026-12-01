package engine

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

// Sweep finishes unowned sessions, keeping any recorded end or recording
// interrupted. It skips live run owners and queued sessions with no end
// intent. A queued end moves to reclaiming for the next pass; other ended
// sessions, including those already reclaiming or orphaned, get one reclaim
// attempt when due. Sweep returns the earliest retry time, or zero if none
// waits. Incomplete attempts and stale listings are normal; audit, store
// and context errors stop the pass.
func (e *Engine) Sweep(ctx context.Context) (next time.Time, err error) {
	defer recoverRunPanic(&err)
	sessions, err := e.store.List()
	if err != nil {
		return time.Time{}, err
	}
	for _, s := range sessions {
		got, err := e.sweepSession(ctx, s)
		switch {
		case waiting(err), err == nil && got.State == session.StateReclaiming:
			next = earliest(next, Due(got))
		case err == nil, errors.Is(err, ErrNotReclaimable), errors.Is(err, ErrNotEndable):
		default:
			return next, err
		}
	}
	return next, ctx.Err()
}

func (e *Engine) sweepSession(ctx context.Context, s session.Session) (session.Session, error) {
	if !reclaimPending(s.State) && !sweepEndable(s) {
		return session.Session{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Session{}, err
	}
	if e.runOwners[s.ID] {
		return session.Session{}, nil
	}
	cur, err := e.load(s.ID)
	if err != nil {
		return session.Session{}, err
	}
	if reclaimPending(cur.State) {
		return e.reclaimDue(ctx, cur)
	}
	return e.sweepEnd(ctx, cur)
}

func sweepEndable(s session.Session) bool {
	return endable(s.State) && (s.State != session.StateQueued || s.EndReason != "")
}

func (e *Engine) sweepEnd(ctx context.Context, cur session.Session) (session.Session, error) {
	if !sweepEndable(cur) {
		return session.Session{}, nil
	}
	result := session.EndResult{
		Reason:   cmp.Or(cur.EndReason, string(EndInterrupted)),
		ExitCode: cur.ExitCode,
	}
	ended, err := e.commitRunEnd(cur.ID, result)
	if err != nil || cur.State == session.StateQueued {
		return ended, err
	}
	return e.reclaimRun(ctx, ended)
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
