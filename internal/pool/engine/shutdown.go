package engine

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/internal/pool/session"
)

// ErrShuttingDown reports that the engine no longer accepts work.
var ErrShuttingDown = errors.New("pool is shutting down")

// Shutdown refuses new runs and ends live sessions using the supplied cleanup
// deadline. Sessions already ending keep their recorded end reason.
func (e *Engine) Shutdown(ctx context.Context) error {
	return errors.Join(e.shutdown(ctx, 50*time.Millisecond), ctx.Err())
}

func (e *Engine) shutdown(ctx context.Context, retryDelay time.Duration) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cleanupTimeout)
		defer cancel()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopping = true
	if err := e.waitForSweep(ctx); err != nil {
		return err
	}
	e.waitForUnlockedWork()
	sessions, err := e.store.List()
	if err != nil {
		return err
	}
	pending, err := e.shutdownWork(ctx, sessions)
	return errors.Join(err, e.reclaimShutdown(ctx, pending, retryDelay))
}

type shutdownItem struct {
	row       session.Session
	failedEnd bool
}

func (e *Engine) shutdownWork(
	ctx context.Context, sessions []session.Session,
) ([]shutdownItem, error) {
	items, err := e.listShutdownWork(sessions)
	pending := make([]shutdownItem, 0, len(items))
	for _, row := range sessions {
		item, ok := items[row.ID]
		if !ok {
			continue
		}
		if item.failedEnd {
			cleanupErr := reclaimWithoutBookkeeping(ctx, item.row.ID, e.tryRemoveResources)
			err = errors.Join(err, cleanupErr)
		} else {
			pending = append(pending, item)
		}
	}
	return pending, err
}

func (e *Engine) listShutdownWork(sessions []session.Session) (map[string]shutdownItem, error) {
	var err error
	items := make(map[string]shutdownItem)
	for _, s := range sessions {
		cur, endErr := e.recordShutdown(s)
		switch {
		case cur.ID != "":
			items[s.ID] = shutdownItem{row: cur}
		case errors.Is(endErr, ErrAuditFailed):
			items[s.ID] = shutdownItem{row: s, failedEnd: true}
		}
		err = errors.Join(err, endErr)
	}
	return items, err
}

func (e *Engine) recordShutdown(s session.Session) (session.Session, error) {
	if err := e.checkSessionPool(s.ID, s.Pool); err != nil {
		return session.Session{}, err
	}
	switch {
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
	pending []shutdownItem,
	delay time.Duration,
) error {
	var reclaimErr error
	const rounds = 3
	for round := range rounds {
		if len(pending) == 0 || ctx.Err() != nil {
			break
		}
		if round > 0 && !waitForRetry(ctx, delay) {
			break
		}
		retry, err := e.shutdownRound(ctx, pending)
		pending = retry
		reclaimErr = errors.Join(reclaimErr, err)
	}
	if len(pending) != 0 {
		reclaimErr = errors.Join(reclaimErr, ErrReclaimIncomplete)
	}
	return errors.Join(reclaimErr, ctx.Err())
}

func (e *Engine) shutdownRound(
	ctx context.Context, pending []shutdownItem,
) ([]shutdownItem, error) {
	retry := pending[:0]
	var errs error
	for i, item := range pending {
		if ctx.Err() != nil {
			return append(retry, pending[i:]...), errs
		}
		again, err := e.shutdownAttempt(ctx, item)
		if again {
			retry = append(retry, item)
		}
		errs = errors.Join(errs, err)
	}
	return retry, errs
}

func (e *Engine) shutdownAttempt(ctx context.Context, item shutdownItem) (bool, error) {
	if e.sweeps(item.row.ID) {
		return true, nil
	}
	cur, closeErr, err := e.attemptReclaimWith(ctx, item.row, e.tryRemoveResources)
	if errors.Is(err, ErrReclaimIncomplete) && ctx.Err() == nil {
		return true, closeErr
	}
	retry := cur.State != session.StateDeleted && ctx.Err() != nil
	if retry && e.shutdownDeletePublished(item.row.ID, err) {
		retry = false
	}
	return retry, errors.Join(closeErr, err)
}

func (e *Engine) shutdownDeletePublished(id string, err error) bool {
	if _, ok := errors.AsType[deleteWriteError](err); !ok {
		return false
	}
	cur, readErr := e.load(id)
	return readErr == nil && cur.ID == id && cur.State == session.StateDeleted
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
