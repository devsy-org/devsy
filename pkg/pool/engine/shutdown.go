package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/session"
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
	sessions, err := e.store.List()
	if err != nil {
		return err
	}
	pending, err := e.shutdownWork(ctx, sessions)
	listedErr := e.reclaimShutdown(ctx, pending, retryDelay)
	cached := e.appendShutdownExpiries(nil, inventoryIDs(sessions))
	return errors.Join(err, listedErr, e.reclaimShutdown(ctx, cached, retryDelay))
}

type shutdownItem struct {
	row        session.Session
	failedEnd  bool
	expiryOnly bool
}

func (e *Engine) shutdownWork(
	ctx context.Context, sessions []session.Session,
) ([]shutdownItem, error) {
	items, err := e.listShutdownWork(ctx, sessions)
	pending := make([]shutdownItem, 0, len(items))
	for _, row := range sessions {
		item, ok := items[row.ID]
		if !ok {
			continue
		}
		if item.failedEnd {
			err = errors.Join(err, e.shutdownAttempt(ctx, item))
		} else {
			pending = append(pending, item)
		}
	}
	return pending, err
}

func (e *Engine) listShutdownWork(
	ctx context.Context, sessions []session.Session,
) (map[string]shutdownItem, error) {
	var err error
	items := make(map[string]shutdownItem)
	for _, s := range sessions {
		cur, endErr := e.recordShutdown(s)
		switch {
		case cur.ID != "" && e.noShutdownWorkspace(cur):
			_, closeErr, reclaimErr := e.attemptReclaimWith(ctx, cur, e.settleNeverStarted)
			endErr = errors.Join(endErr, closeErr, reclaimErr)
		case cur.ID != "":
			items[s.ID] = shutdownItem{row: cur}
		case errors.Is(endErr, ErrAuditFailed) && !e.noShutdownWorkspace(s):
			items[s.ID] = shutdownItem{row: s, failedEnd: true}
		}
		err = errors.Join(err, endErr)
	}
	return items, err
}

func (e *Engine) noShutdownWorkspace(row session.Session) bool {
	_, tracked := e.expiries[row.ID]
	return !tracked && session.OwnsID(e.pool, row.ID) && !mayHaveWorkspace(row)
}

func (e *Engine) settleNeverStarted(_ context.Context, id string) (outcome, error) {
	return e.closeReclaimed(id, outcome{result: resultDeleted}), nil
}

func (e *Engine) appendShutdownExpiries(
	pending []shutdownItem, listed map[string]bool,
) []shutdownItem {
	for _, id := range slices.Sorted(maps.Keys(e.expiries)) {
		if !listed[id] && !e.runOwners[id] && e.needsExpiryReclaim(id) {
			pending = append(pending, shutdownItem{row: session.Session{ID: id}, expiryOnly: true})
		}
	}
	return pending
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
		err := e.shutdownAttempt(ctx, item)
		if errors.Is(err, ErrReclaimIncomplete) {
			retry = append(retry, item)
		} else {
			errs = errors.Join(errs, err)
		}
	}
	return retry, errs
}

func (e *Engine) shutdownAttempt(ctx context.Context, item shutdownItem) error {
	id := item.row.ID
	if e.sweeps(id) || (item.expiryOnly && e.runOwners[id]) {
		return ErrReclaimIncomplete
	}
	err := e.reclaimShutdownItem(ctx, item)
	if ctx.Err() != nil {
		return errors.Join(err, ctx.Err(), ErrReclaimIncomplete)
	}
	return err
}

func (e *Engine) reclaimShutdownItem(ctx context.Context, item shutdownItem) error {
	switch {
	case item.expiryOnly:
		return e.reclaimExpired(ctx, item.row.ID, e.tryRemoveResources)
	case item.failedEnd:
		return reclaimWithoutBookkeeping(ctx, item.row.ID, e.tryRemoveResources)
	default:
		_, closeErr, err := e.attemptReclaim(ctx, item.row)
		return errors.Join(closeErr, err)
	}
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
