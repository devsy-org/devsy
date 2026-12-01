package engine

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

type sweepAttempt struct {
	id   string
	done chan struct{}
}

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
		case got.ID != "" && waiting(err), err == nil && got.State == session.StateReclaiming:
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
	if e.stopping || e.sweeping != nil || e.runOwners[s.ID] {
		return session.Session{}, nil
	}
	return e.sweepLocked(ctx, s.ID)
}

func (e *Engine) sweepLocked(ctx context.Context, id string) (session.Session, error) {
	cur, err := e.load(id)
	if err != nil {
		return session.Session{}, err
	}
	cleanup, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	if reclaimPending(cur.State) {
		return e.reclaimDue(cleanup, cur, e.sweepRemoveResources)
	}
	return e.sweepEnd(cleanup, cur)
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
	if errors.Is(err, ErrAuditFailed) && cur.State != session.StateQueued {
		return ended, errors.Join(
			err,
			reclaimAfterAuditFailure(ctx, cur.ID, e.sweepRemoveResources),
		)
	}
	if err != nil || cur.State == session.StateQueued {
		return ended, err
	}
	return e.reclaimOnce(ctx, ended, e.sweepRemoveResources)
}

func (e *Engine) sweeps(id string) bool {
	return e.sweeping != nil && e.sweeping.id == id
}

func (e *Engine) sweepRemoveResources(ctx context.Context, id string) (outcome, error) {
	out, err := e.sweepProvider(ctx, id)
	return e.closeReclaimed(id, out), err
}

// The claim prevents two reclaim attempts on the session while the lock is released.
func (e *Engine) sweepProvider(ctx context.Context, id string) (outcome, error) {
	attempt := &sweepAttempt{id: id, done: make(chan struct{})}
	e.sweeping = attempt
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.sweeping = nil
		close(attempt.done)
	}()
	return e.tryRemoveProviderResources(ctx, id)
}

func (e *Engine) waitForSweep(ctx context.Context) error {
	if e.sweeping == nil {
		return nil
	}
	done := e.sweeping.done
	e.mu.Unlock()
	defer e.mu.Lock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return errors.Join(ctx.Err(), ErrReclaimIncomplete)
	}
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
