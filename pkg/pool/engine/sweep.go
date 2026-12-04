package engine

import (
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

// Sweep expires unowned sessions and recovers abandoned runs. It keeps
// recorded end intent and skips live owners, whose run context enforces TTL.
// A queued end moves to reclaiming for the next pass. Other ended sessions
// get one reclaim attempt when due. Sweep returns the earliest expiry or
// retry time, or zero if none waits. Store failures back off bookkeeping,
// while verified expired workspaces remain eligible for cleanup after a successful list.
func (e *Engine) Sweep(ctx context.Context) (next time.Time, err error) {
	defer recoverRunPanic(&err)
	sessions, err := e.store.List()
	if err != nil {
		return time.Time{}, err
	}
	e.expireSweepRetries()
	next, err = e.sweepRows(ctx, sessions)
	if fenceErr := e.refreshQueueFence(); fenceErr != nil {
		return next, errors.Join(err, fenceErr)
	}
	wake, retryErr := e.retrySweepExpiries(ctx, inventoryIDs(sessions))
	return earliest(next, wake), errors.Join(err, retryErr)
}

func inventoryIDs(sessions []session.Session) map[string]bool {
	ids := make(map[string]bool, len(sessions))
	for _, row := range sessions {
		ids[row.ID] = true
	}
	return ids
}

func (e *Engine) sweepRows(ctx context.Context, sessions []session.Session) (time.Time, error) {
	var next time.Time
	var failures []error
	for _, s := range sessions {
		if ctx.Err() != nil {
			break
		}
		wake, err := e.sweepSession(ctx, s)
		next = earliest(next, wake)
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
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkSessionPool(s.ID, s.Pool); err != nil {
		return time.Time{}, err
	}
	if s.State == session.StateDeleted {
		e.forgetDeletedExpiry(s)
		return time.Time{}, nil
	}
	if !e.canSweep(ctx, s) {
		return time.Time{}, nil
	}
	e.latchExpiry(s.ID)
	if retry := e.sweepRetries[s.ID]; retry.After(e.now()) {
		return retry, nil
	}
	cur, wake, err := e.sweepLocked(ctx, s.ID, e.sweepRemoveResources)
	retry, err := e.sweepResult(ctx, s.ID, cur, err)
	return earliest(wake, retry), err
}

func (e *Engine) canSweep(ctx context.Context, s session.Session) bool {
	return (reclaimPending(s.State) || endable(s.State)) &&
		ctx.Err() == nil && !e.isStopping() && e.sweeping == nil && !e.runOwners[s.ID]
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

func (e *Engine) sweepLocked(
	ctx context.Context, id string, remove resourceRemover,
) (_ session.Session, _ time.Time, err error) {
	defer recoverRunPanic(&err)
	cleanup, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	cur, err := e.load(id)
	if err != nil {
		return session.Session{}, time.Time{}, err
	}
	e.trackExpiry(cur, session.EndResult{}, false)
	if reclaimPending(cur.State) {
		reclaimed, err := e.reclaimDue(cleanup, cur, remove)
		return reclaimed, time.Time{}, err
	}
	reason, wake := e.sweepDeadline(cur, e.now())
	if reason == "" {
		return session.Session{}, wake, nil
	}
	ended, err := e.sweepEnd(cleanup, cur, reason, remove)
	return ended, time.Time{}, err
}

func (e *Engine) sweepEnd(
	ctx context.Context, cur session.Session, reason EndReason, remove resourceRemover,
) (session.Session, error) {
	result := session.EndResult{
		Reason:   string(reason),
		ExitCode: cur.ExitCode,
	}
	if reason == EndTTL {
		e.queueExpiry.mark(cur)
	}
	e.trackExpiry(cur, result, reason == EndTTL)
	loaded, err := e.load(cur.ID)
	if err != nil {
		return session.Session{}, err
	}
	ended, err := e.endLoaded(loaded, session.StateReclaiming, result)
	if cur.State == session.StateQueued {
		return ended, err
	}
	if err != nil {
		if e.useObservedExpiry(cur, err) {
			return ended, errors.Join(err, e.reclaimObservedExpiry(ctx, cur, remove))
		}
		return ended, e.cleanupEndError(ctx, cur.ID, err, remove)
	}
	return e.reclaimOnce(ctx, ended, remove)
}

func (e *Engine) useObservedExpiry(cur session.Session, err error) bool {
	_, tracked := e.expiries[cur.ID]
	return !tracked && !errors.Is(err, ErrForeignPool) && !errors.Is(err, ErrNotEndable) &&
		mayHaveWorkspace(cur) && e.rowExpired(cur)
}

func (e *Engine) retrySweepExpiries(
	ctx context.Context, handled map[string]bool,
) (_ time.Time, err error) {
	defer recoverRunPanic(&err)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.isStopping() || e.sweeping != nil {
		return time.Time{}, nil
	}
	return e.retryExpired(
		ctx,
		expiryPass{handled: handled, remove: e.sweepRemoveResources, sweep: true},
	)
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
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}
