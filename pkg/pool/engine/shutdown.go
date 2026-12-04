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
	e.cancelStartups()
	if err := e.waitForSweep(ctx); err != nil {
		return err
	}
	done := make(map[string]bool)
	var endErr error
	for {
		pending, listFailed, err := e.shutdownWork(done)
		endErr = errors.Join(endErr, err, e.reclaimShutdown(ctx, pending, retryDelay))
		if !e.hasShutdownWaiters(listFailed) {
			return endErr
		}
		if err := e.waitForRunWork(ctx); err != nil {
			return errors.Join(endErr, err, ErrReclaimIncomplete)
		}
	}
}

func (e *Engine) hasShutdownWaiters(listFailed bool) bool {
	return len(e.startups) != 0 || len(e.runCleanups) != 0 ||
		(listFailed && len(e.runOwners) != 0)
}

type shutdownItem struct {
	row        session.Session
	failedEnd  bool
	expiryOnly bool
}

func (e *Engine) shutdownWork(done map[string]bool) ([]shutdownItem, bool, error) {
	items, listFailed, err := e.listShutdownWork(done)
	e.addShutdownExpiries(items, done)
	pending := make([]shutdownItem, 0, len(items))
	for _, id := range slices.Sorted(maps.Keys(items)) {
		pending = append(pending, items[id])
		done[id] = true
	}
	return pending, listFailed, err
}

func (e *Engine) listShutdownWork(done map[string]bool) (map[string]shutdownItem, bool, error) {
	sessions, listErr := e.store.List()
	err := listErr
	items := make(map[string]shutdownItem)
	for _, s := range sessions {
		if done[s.ID] || e.runWorkInProgress(s.ID) {
			continue
		}
		cur, endErr := e.recordShutdown(s)
		switch {
		case cur.ID != "":
			items[s.ID] = shutdownItem{row: cur}
		case errors.Is(endErr, ErrAuditFailed):
			items[s.ID] = shutdownItem{row: s, failedEnd: true}
		}
		err = errors.Join(err, endErr)
	}
	return items, listErr != nil, err
}

func (e *Engine) addShutdownExpiries(items map[string]shutdownItem, done map[string]bool) {
	for id := range e.expiries {
		if _, listed := items[id]; !listed && !done[id] && !e.runOwners[id] &&
			e.needsExpiryReclaim(id) {
			items[id] = shutdownItem{row: session.Session{ID: id}, expiryOnly: true}
		}
	}
}

func (e *Engine) recordShutdown(s session.Session) (session.Session, error) {
	if err := e.checkSessionPool(s.ID, s.Pool); err != nil {
		return session.Session{}, err
	}
	s, err := e.load(s.ID)
	if err != nil {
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
	deadline, _ := ctx.Deadline()
	retry := pending[:0]
	var errs error
	for i, item := range pending {
		if ctx.Err() != nil {
			return append(retry, pending[i:]...), errs
		}
		budget := time.Until(deadline) / time.Duration(len(pending)-i)
		err := e.shutdownAttempt(ctx, item, budget)
		if errors.Is(err, ErrReclaimIncomplete) {
			retry = append(retry, item)
		} else {
			errs = errors.Join(errs, err)
		}
	}
	return retry, errs
}

func (e *Engine) shutdownAttempt(
	ctx context.Context,
	item shutdownItem,
	budget time.Duration,
) error {
	id := item.row.ID
	if e.runWorkInProgress(id) || e.sweeps(id) ||
		(item.expiryOnly && e.runOwners[id]) {
		return ErrReclaimIncomplete
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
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
		return e.cleanupEndError(ctx, item.row.ID, ErrAuditFailed, e.tryRemoveResources)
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
