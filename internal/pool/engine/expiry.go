package engine

import (
	"maps"
	"time"

	"github.com/devsy-org/devsy/internal/pool/session"
)

// Keep verified expiry independent of store access and recorded job outcomes.
type sessionExpiry struct {
	keyHash  [32]byte // Do not retain the caller's raw key after Run returns.
	deadline time.Time
	outcome  session.EndResult
	expired  bool
	removed  bool
}

func (x sessionExpiry) due(now time.Time) bool {
	return x.expired || (!x.deadline.IsZero() && !x.deadline.After(now))
}

func (e *Engine) reserveExpiry(cur session.Session) error {
	if !session.OwnsID(e.pool, cur.ID) || cur.Pool != e.pool {
		return ErrForeignPool
	}
	if e.runtimeFull() {
		return session.ErrPoolFull
	}
	x := sessionExpiry{}
	if e.ttl > 0 {
		x.deadline = e.now().Add(e.ttl)
	}
	e.expiries[cur.ID] = x
	return nil
}

func (e *Engine) runtimeFull() bool {
	// Capacity counts tickets whose provider resources are not proven gone.
	active := 0
	for _, expiry := range e.expiries {
		if !expiry.removed {
			active++
		}
	}
	return active >= e.runtimeLimit
}

func (e *Engine) trackExpiry(cur session.Session, result session.EndResult, expired bool) {
	x, ok := e.expiries[cur.ID]
	if !ok || cur.Pool != e.pool {
		return
	}
	x.observe(cur, result, expired)
	e.expiries[cur.ID] = x
}

func (x *sessionExpiry) observe(cur session.Session, result session.EndResult, expired bool) {
	x.expired = x.expired || expired || EndReason(cur.EndReason) == EndTTL
	if x.outcome.Reason == "" {
		x.outcome = copyEndResult(result)
	}
}

func copyEndResult(result session.EndResult) session.EndResult {
	if result.ExitCode != nil {
		code := *result.ExitCode
		result.ExitCode = &code
	}
	return result
}

func (e *Engine) latchExpiry(id string) {
	x := e.expiries[id]
	if !x.expired && x.due(e.now()) {
		x.expired = true
		e.expiries[id] = x
	}
}

func (e *Engine) confirmExpiryRemoval(id string) {
	if x, ok := e.expiries[id]; ok {
		x.removed = true
		e.expiries[id] = x
	}
}

func (e *Engine) forgetDeletedExpiry(cur session.Session) {
	if e.expiries[cur.ID].removed {
		delete(e.expiries, cur.ID)
	}
}

func (e *Engine) bindExpiryKey(id string, keyHash [32]byte) {
	if expiry, ok := e.expiries[id]; ok {
		expiry.keyHash = keyHash
		e.expiries[id] = expiry
	}
}

func (e *Engine) discardRemovedBeforeAdmit(keyHash [32]byte) error {
	// Admit can recreate an absent row with the same ID.
	for id, expiry := range e.expiries {
		if expiry.keyHash != keyHash || !expiry.removed || !e.expiryUnclaimed(id) {
			continue
		}
		rows, err := e.store.List()
		if err != nil {
			return err
		}
		e.discardMissingExpiries(rows, &keyHash)
		break
	}
	return nil
}

func (e *Engine) expiryUnclaimed(id string) bool {
	return !e.runOwners[id] && !e.sweeps(id)
}

func (e *Engine) discardMissingExpiries(rows []session.Session, keyHash *[32]byte) {
	listed := make(map[string]bool, len(e.expiries))
	for _, row := range rows {
		if _, ok := e.expiries[row.ID]; ok {
			listed[row.ID] = true
		}
	}
	maps.DeleteFunc(e.expiries, func(id string, expiry sessionExpiry) bool {
		return !listed[id] && e.expiryUnclaimed(id) &&
			(keyHash == nil || (expiry.removed && expiry.keyHash == *keyHash))
	})
}
