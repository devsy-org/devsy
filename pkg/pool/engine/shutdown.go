package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

// ErrShuttingDown reports that the engine no longer accepts work.
var ErrShuttingDown = errors.New("pool is shutting down")

// Shutdown refuses new runs and ends live sessions using the supplied cleanup
// deadline. Sessions already ending keep their recorded end reason.
func (e *Engine) Shutdown(ctx context.Context) error {
	return e.shutdown(ctx, 50*time.Millisecond)
}

func (e *Engine) shutdown(ctx context.Context, retryDelay time.Duration) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopping = true
	if err := e.stopWorkspaceStartups(ctx); err != nil {
		return err
	}
	if err := e.waitForSweep(ctx); err != nil {
		return err
	}
	sessions, err := e.store.List()
	if err != nil {
		return err
	}
	var pending []session.Session
	var failedEnds []string
	var endErr error
	for _, s := range sessions {
		cur, err := e.recordShutdown(s)
		switch {
		case err != nil && (errors.Is(err, ErrAuditFailed) || e.hasExpiredWorkspace(s.ID)):
			failedEnds = append(failedEnds, s.ID)
		case cur.ID != "":
			pending = append(pending, cur)
		}
		endErr = errors.Join(endErr, err)
	}
	for _, id := range failedEnds {
		endErr = errors.Join(endErr, reclaimWithoutBookkeeping(ctx, id, e.tryRemoveResources))
	}
	return errors.Join(endErr, e.reclaimShutdown(ctx, pending, retryDelay))
}

func (e *Engine) recordShutdown(s session.Session) (session.Session, error) {
	switch {
	case s.Pool != e.pool:
		return session.Session{}, ErrForeignPool
	case endable(s.State):
		return e.endLocked(s.ID, session.StateReclaiming, EndInterrupted)
	case s.State == session.StateReclaiming || s.State == session.StateOrphaned:
		return s, nil
	default:
		return session.Session{}, nil
	}
}

func (e *Engine) reclaimShutdown(
	ctx context.Context,
	pending []session.Session,
	delay time.Duration,
) error {
	var reclaimErr error
	for attempt := range 3 {
		if len(pending) == 0 || ctx.Err() != nil {
			break
		}
		if attempt > 0 && !waitForRetry(ctx, delay) {
			break
		}
		pending = slices.DeleteFunc(pending, func(s session.Session) bool {
			_, closeErr, err := e.attemptReclaim(ctx, s)
			reclaimErr = errors.Join(reclaimErr, closeErr)
			if errors.Is(err, ErrReclaimIncomplete) {
				return false
			}
			reclaimErr = errors.Join(reclaimErr, err)
			return true
		})
	}
	if len(pending) != 0 {
		reclaimErr = errors.Join(reclaimErr, ErrReclaimIncomplete)
	}
	return errors.Join(reclaimErr, ctx.Err())
}

func waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
