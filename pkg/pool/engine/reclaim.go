package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	// MaxFailures is the number of failed attempts after which a reclaiming
	// session becomes orphaned. Attempts continue after that.
	MaxFailures = 5

	backoffBase = time.Second
	backoffMax  = 5 * time.Minute

	resultDeleted = "deleted"
	resultPartial = "partial"
	resultFailed  = "failed"

	kindContainer = "container"
)

// auditKinds maps provider resource kinds to the audit enum. A kind not listed
// is left out of devsy.reclaim.remaining rather than failing the audit write.
var auditKinds = map[string]string{
	"workspace":      kindContainer,
	"container":      kindContainer,
	"volume":         "volume",
	"network":        "network",
	"sidecar":        "sidecar",
	"network_policy": "network_policy",
	"service":        "service",
}

// Backoff is the wait after the nth attempt: 1s doubling to a cap of 5m.
func Backoff(attempts int) time.Duration {
	switch {
	case attempts <= 0:
		return 0
	case attempts > 9:
		return backoffMax
	default:
		return min(backoffBase<<(attempts-1), backoffMax)
	}
}

// Due is when the next reclaim attempt may run. The wait counts from when the
// last attempt count was stored, at the start of that attempt. The move to
// orphaned stores a newer time, at the end of the fifth attempt.
func Due(s session.Session) time.Time {
	return s.Updated.Add(Backoff(s.Attempts))
}

type outcome struct {
	result    string
	remaining []string
	closeErr  error
	foreign   bool
}

type resourceRemover func(context.Context, string) (outcome, error)

// Reclaim runs one attempt on a reclaiming or orphaned session that is due.
// It stores the attempt count before touching the provider, then removes the
// session's resources. Successful removal and a fresh listing must both
// confirm cleanup. It records session.reclaim before any state change. A
// session becomes deleted once its resources are gone, even if channel Close
// reports an error. The MaxFailures-th incomplete attempt makes a reclaiming
// session orphaned. An incomplete attempt returns ErrReclaimIncomplete. An attempt
// already in progress in Sweep or Run also returns ErrReclaimIncomplete. An attempt
// that is not due returns ErrNotDue with the session as loaded, even when the
// context is canceled. A context seen canceled before the attempt count is
// stored changes nothing. One seen canceled after the provider calls keeps the
// stored count, because it is written before the provider is touched, and
// writes no event or state change. Such an attempt counts toward MaxFailures
// and lengthens the next wait. A cancel that arrives during the result audit
// does not stop it, and the transition then runs unless the audit or store
// fails.
func (e *Engine) Reclaim(ctx context.Context, id string) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cur, err := e.load(id)
	if err != nil {
		return cur, err
	}
	if e.sweeps(cur.ID) || e.runCleanups[cur.ID] {
		return cur, ErrReclaimIncomplete
	}
	return e.reclaimDue(ctx, cur, e.tryRemoveResources)
}

func (e *Engine) reclaimDue(
	ctx context.Context, cur session.Session, remove resourceRemover,
) (session.Session, error) {
	if !reclaimPending(cur.State) {
		return session.Session{}, ErrNotReclaimable
	}
	// A wait longer than the cap means the clock stepped back; do not stall.
	if wait := Due(cur).Sub(e.now()); wait > 0 && wait <= backoffMax {
		return cur, ErrNotDue
	}
	return e.reclaimOnce(ctx, cur, remove)
}

func (e *Engine) reclaimOnce(
	ctx context.Context, cur session.Session, remove resourceRemover,
) (session.Session, error) {
	next, closeErr, err := e.attemptReclaimWith(ctx, cur, remove)
	return next, errors.Join(err, closeErr)
}

func reclaimPending(state session.State) bool {
	return state == session.StateReclaiming || state == session.StateOrphaned
}

func (e *Engine) attemptReclaim(
	ctx context.Context, cur session.Session,
) (session.Session, error, error) {
	return e.attemptReclaimWith(ctx, cur, e.tryRemoveResources)
}

func (e *Engine) attemptReclaimWith(
	ctx context.Context, cur session.Session, remove resourceRemover,
) (session.Session, error, error) {
	if err := ctx.Err(); err != nil {
		return cur, nil, err
	}
	e.trackExpiry(cur, session.EndResult{}, false)
	e.latchExpiry(cur.ID)
	counted, err := e.store.CountReclaimAttempt(cur.ID)
	if err != nil {
		return session.Session{}, nil, errors.Join(err, e.reclaimObservedExpiry(ctx, cur, remove))
	}
	cur = counted
	e.trackExpiry(cur, session.EndResult{}, false)
	out, removeErr := remove(ctx, cur.ID)
	if err := ctx.Err(); err != nil {
		return cur, out.closeErr, err
	}
	cur, err = e.settle(cur, out)
	return cur, out.closeErr, errors.Join(removeErr, err)
}

func (e *Engine) tryRemoveResources(ctx context.Context, id string) (outcome, error) {
	out, err := e.tryRemoveProviderResources(ctx, id)
	return e.closeReclaimed(id, out), err
}

func (e *Engine) tryRemoveRunResources(ctx context.Context, id string) (outcome, error) {
	if _, tracked := e.expiries[id]; !tracked || !e.runOwners[id] {
		return e.tryRemoveResources(ctx, id)
	}
	out, err := e.runReclaimProvider(ctx, id)
	return e.closeReclaimed(id, out), err
}

func (e *Engine) runReclaimProvider(ctx context.Context, id string) (outcome, error) {
	// Shutdown can reclaim a run-owned workspace unless Run is already removing it.
	e.runCleanups[id] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.runCleanups, id)
		e.notifyRunWorkDone()
	}()
	return e.tryRemoveProviderResources(ctx, id)
}

func (e *Engine) tryRemoveProviderResources(
	ctx context.Context,
	id string,
) (out outcome, err error) {
	defer func() {
		if recover() != nil {
			out = outcome{result: resultFailed}
			err = ErrRunPanic
		}
	}()
	return e.removeProviderResources(ctx, id), nil
}

func (e *Engine) removeResources(ctx context.Context, id string) outcome {
	return e.closeReclaimed(id, e.removeProviderResources(ctx, id))
}

func (e *Engine) removeProviderResources(ctx context.Context, id string) outcome {
	reclaimErr := e.provider.Reclaim(ctx, e.pool, id)
	if refusedOwnership(reclaimErr) {
		// List hides what the provider refused to touch, so an empty listing
		// proves nothing here.
		return outcome{result: resultFailed, foreign: errors.Is(reclaimErr, provider.ErrPoolRoot)}
	}
	listed, err := e.provider.List(ctx, e.pool)
	if err != nil {
		return outcome{result: resultFailed}
	}
	owned, _, err := provider.Classify(e.pool, listed)
	if err != nil {
		return outcome{result: resultFailed}
	}
	left := owned[id]
	if len(left) != 0 {
		return outcome{result: resultPartial, remaining: kindsOf(left)}
	}
	if reclaimErr != nil {
		return outcome{result: resultFailed}
	}
	return outcome{result: resultDeleted}
}

func (e *Engine) closeReclaimed(id string, out outcome) outcome {
	if out.foreign {
		delete(e.expiries, id)
	}
	if out.result == resultDeleted {
		e.confirmExpiryRemoval(id)
		out.closeErr = e.closeChannel(id)
	}
	return out
}

func (e *Engine) closeChannel(id string) (err error) {
	defer recoverRunPanic(&err)
	ch := e.openChannels[id]
	if ch == nil {
		return nil
	}
	defer delete(e.openChannels, id)
	return ch.Close()
}

func refusedOwnership(err error) bool {
	return errors.Is(err, provider.ErrPoolRoot) ||
		errors.Is(err, session.ErrPoolLocked) ||
		errors.Is(err, provider.ErrOwnershipUnverified) ||
		errors.Is(err, provider.ErrInvalidSession)
}

func kindsOf(resources []provider.Resource) []string {
	var kinds []string
	for _, r := range resources {
		if kind, ok := auditKinds[r.Kind]; ok && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	slices.Sort(kinds)
	return kinds
}

func (e *Engine) settle(cur session.Session, out outcome) (session.Session, error) {
	if err := e.auditReclaim(cur, out); err != nil {
		return cur, err
	}
	return e.advance(cur, out, isOrphaned(cur, out))
}

func (e *Engine) auditReclaim(cur session.Session, out outcome) error {
	return e.audit(
		envelope.AuditSessionReclaim,
		cur.ID,
		reclaimData(cur, out, isOrphaned(cur, out)),
	)
}

func isOrphaned(s session.Session, out outcome) bool {
	return s.State == session.StateOrphaned ||
		(out.result != resultDeleted && s.Attempts >= MaxFailures)
}

func (e *Engine) advance(
	cur session.Session, out outcome, orphaned bool,
) (session.Session, error) {
	switch {
	case out.result == resultDeleted:
		next, err := e.store.Transition(cur.ID, cur.State, session.StateDeleted, cur.Reason)
		if err == nil {
			delete(e.expiries, cur.ID)
		}
		return next, err
	case orphaned && cur.State == session.StateReclaiming:
		next, err := e.store.Transition(cur.ID, cur.State, session.StateOrphaned, cur.Reason)
		if err != nil {
			return session.Session{}, err
		}
		return next, ErrReclaimIncomplete
	default:
		return cur, ErrReclaimIncomplete
	}
}

func reclaimData(s session.Session, out outcome, orphaned bool) map[string]any {
	data := map[string]any{
		attrkey.ReclaimResult:   out.result,
		attrkey.ReclaimAttempts: s.Attempts,
		attrkey.ReclaimOrphaned: orphaned,
	}
	if out.closeErr != nil {
		data[attrkey.ReclaimResult] = resultFailed
	}
	if len(out.remaining) > 0 {
		data[attrkey.ReclaimRemaining] = out.remaining
	}
	return data
}
