package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

type sweepAttempt struct {
	id   string
	done chan struct{}
}

const sweepErrorDelay = 5 * time.Second

// Sweep finishes unowned sessions, keeping any recorded end or recording
// interrupted. It skips live run owners and queued sessions with no end
// intent. A queued end moves to reclaiming for the next pass; other ended
// sessions, including those already reclaiming or orphaned, get one reclaim
// attempt when due. Sweep returns the earliest retry time, or zero if none
// waits. A session-local failure is reported and backs off that session.
// Only a failed listing or cancellation of ctx stops the pass.
func (e *Engine) Sweep(ctx context.Context) (next time.Time, err error) {
	defer recoverRunPanic(&err)
	sessions, err := e.store.List()
	if err != nil {
		return time.Time{}, err
	}
	e.expireSweepRetries()
	var failures []error
	for _, s := range sessions {
		if ctx.Err() != nil {
			break
		}
		wake, err := e.sweepSession(ctx, s)
		if !wake.IsZero() {
			next = earliest(next, wake)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return next, errors.Join(append(failures, ctx.Err())...)
}

func (e *Engine) expireSweepRetries() {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	maps.DeleteFunc(e.sweepRetries, func(_ string, retry time.Time) bool {
		return !retry.After(now) || retry.Sub(now) > sweepErrorDelay
	})
}

func (e *Engine) sweepSession(ctx context.Context, s session.Session) (time.Time, error) {
	if !reclaimPending(s.State) && !sweepEndable(s) {
		return time.Time{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil || e.stopping || e.sweeping != nil || e.runOwners[s.ID] {
		return time.Time{}, nil
	}
	if retry := e.sweepRetries[s.ID]; retry.After(e.now()) {
		return retry, nil
	}
	cur, err := e.sweepLocked(ctx, s.ID)
	return e.sweepResult(ctx, s.ID, cur, err)
}

func (e *Engine) sweepResult(
	ctx context.Context, id string, cur session.Session, err error,
) (time.Time, error) {
	switch {
	case cur.ID != "" && waiting(err), err == nil && cur.State == session.StateReclaiming:
		return Due(cur), nil
	case err == nil,
		ctx.Err() != nil,
		errors.Is(err, ErrNotReclaimable),
		errors.Is(err, ErrNotEndable):
		return time.Time{}, nil
	default:
		retry := e.now().Add(sweepErrorDelay)
		e.sweepRetries[id] = retry
		return retry, err
	}
}

func (e *Engine) sweepLocked(ctx context.Context, id string) (_ session.Session, err error) {
	defer recoverRunPanic(&err)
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
