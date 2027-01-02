// Package engine moves pool sessions through their states. Each state change
// writes its audit event first, so a failed audit write leaves the session
// where it was. The engine is the only writer of session state and serializes
// its own state changes.
//
// Run one Engine per pool. The mutex only orders calls on one Engine, so two
// Engines on one store can race on a change. The pool lock keeps a second
// process out of the store.
//
// The store holds the committed state and reason. An audit event is written
// before its transition, so it records intent: a failed or interrupted
// transition can leave an event for a change that did not commit, or a change
// that did (a directory sync error after the rename), so reload to find out.
// The store records the first end reason and time before writing session.end.
// A retry uses that intent and the audit writer skips a duplicate. A retry
// of session.reclaim writes a record for the next attempt. An orphan
// session has no record to retry from, so Reconcile writes its session.reclaim
// first, with result partial, and then the outcome. A failure or cancel before
// the removal finishes leaves the resources, and the next pass writes both
// again. Once the removal has finished, a failed or canceled outcome write
// leaves the partial event as the only one: nothing remains to find, so no
// later pass writes the outcome, and partial does not prove anything is left.
// Read state and reason from the store, and treat repeated events for one
// session as retries.
package engine

import (
	"cmp"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/signals/envelope"
)

const actorID = "pool"

// Errors a caller can test with errors.Is.
var (
	// ErrAuditFailed wraps any audit write failure.
	ErrAuditFailed = errors.New("audit write failed")
	// ErrInvalidEndReason reports an end reason outside the audit enum.
	ErrInvalidEndReason = errors.New("end reason is not valid")
	// ErrForeignPool reports a session record that belongs to another pool.
	ErrForeignPool = errors.New("session belongs to another pool")
	// ErrNotEndable reports a session that cannot end from its state.
	ErrNotEndable = errors.New("session cannot end from its state")
	// ErrHasOwner reports that a run owns the session and must end it.
	ErrHasOwner = errors.New("session has a live run owner")
	// ErrNotReclaimable reports a session that is not reclaiming or orphaned.
	ErrNotReclaimable = errors.New("session is not being reclaimed")
	// ErrNotDue reports a reclaim attempt that came before its backoff ended.
	ErrNotDue = errors.New("reclaim attempt is not due")
	// ErrReclaimIncomplete reports an attempt that left resources behind. The
	// attempt is recorded and the session will be retried.
	ErrReclaimIncomplete = errors.New("reclaim did not remove every resource")
)

// Auditor appends audit events. *audit.Writer satisfies it.
type Auditor interface {
	Write(audit.Event) error
}

// Store is the part of *session.Store the engine uses.
type Store interface {
	Limits() session.Limits
	Admit(key string) (session.Admission, error)
	Promote() (session.Session, bool, error)
	Load(id string) (session.Session, error)
	List() ([]session.Session, error)
	RecordEndResult(id string, result session.EndResult) (session.Session, error)
	Transition(id string, from, to session.State, reason string) (session.Session, error)
	CountReclaimAttempt(id string) (session.Session, error)
	RememberRemoval(session.Session)
}

// Config wires an Engine. Now defaults to time.Now. Except during startup
// and Sweep provider calls, the engine can hold its mutex across calls to its
// dependencies, which must not call back into the Engine. A provider must
// return promptly when its context ends. Run requires Channels and SpawnSpec.
// The engine owns each opened channel until the provider confirms the
// session's resources are gone.
type Config struct {
	Pool         string
	Store        Store
	Audit        Auditor
	Provider     provider.Provider
	ProviderName string
	Now          func() time.Time
	Channels     ChannelOpener
	// SpawnSpec is the legacy Run fallback and bypasses preparation.
	// Production callers must use RunWithSpec with a specbuild.Built.
	SpawnSpec    func(session.Session) provider.Spec
	SpawnTimeout time.Duration
	IdleTimeout  time.Duration
	TTL          time.Duration
	// Stopping hands canceled runs without an expired workspace to Shutdown.
	Stopping func() bool
	// WaitForSlot keeps an admitted run queued until an active slot is free.
	WaitForSlot bool
}

// Engine applies state changes to the sessions of one pool.
type Engine struct {
	mu            sync.Mutex
	stopping      bool
	stopRequested func() bool
	pool          string
	store         Store
	auditor       Auditor
	provider      provider.Provider
	providerName  string
	now           func() time.Time
	channels      ChannelOpener
	openChannels  map[string]SessionChannel
	runOwners     map[string]bool
	expiries      map[string]sessionExpiry
	runtimeLimit  int
	sweeping      *sweepAttempt
	unlocked      map[string]chan struct{}
	removals      map[string]bool
	pruned        time.Time
	sweepRetries  map[string]time.Time
	spawnSpec     func(session.Session) provider.Spec
	spawnTimeout  time.Duration
	idleTimeout   time.Duration
	ttl           time.Duration
	waitForSlot   bool
}

// New checks cfg and returns an Engine.
func New(cfg Config) (*Engine, error) {
	if !poolconfig.ValidPoolName(cfg.Pool) {
		return nil, provider.ErrInvalidPool
	}
	if cfg.Store == nil || cfg.Audit == nil || cfg.Provider == nil {
		return nil, errors.New("engine requires a store, an auditor and a provider")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	limits := cfg.Store.Limits()
	return &Engine{
		pool: cfg.Pool, store: cfg.Store, auditor: cfg.Audit,
		provider: cfg.Provider, now: cfg.Now, channels: cfg.Channels, spawnSpec: cfg.SpawnSpec,
		providerName:  cmp.Or(cfg.ProviderName, "docker"),
		openChannels:  make(map[string]SessionChannel),
		runOwners:     make(map[string]bool),
		unlocked:      make(map[string]chan struct{}),
		removals:      make(map[string]bool),
		expiries:      make(map[string]sessionExpiry),
		runtimeLimit:  limits.MaxConcurrent,
		sweepRetries:  make(map[string]time.Time),
		stopRequested: cfg.Stopping,
		spawnTimeout:  cfg.SpawnTimeout,
		idleTimeout:   cfg.IdleTimeout,
		ttl:           cfg.TTL,
		waitForSlot:   cfg.WaitForSlot,
	}, nil
}

// load reads a session and refuses one the store holds for another pool, so a
// miswired store cannot make the engine audit or delete the wrong pool's work.
func (e *Engine) load(id string) (session.Session, error) {
	cur, err := e.store.Load(id)
	if err != nil {
		if errors.Is(err, ErrForeignPool) {
			delete(e.expiries, id)
		}
		return session.Session{}, err
	}
	if err := e.checkSessionPool(id, cur.Pool); err != nil {
		return session.Session{}, err
	}
	return cur, nil
}

func (e *Engine) checkSessionPool(id, pool string) error {
	if pool != e.pool {
		delete(e.expiries, id)
		return ErrForeignPool
	}
	return nil
}

func (e *Engine) audit(typ, id string, data map[string]any) error {
	return e.writeAudit(audit.Event{
		Type:    typ,
		Session: id,
		Data:    data,
	})
}

func (e *Engine) writeAudit(event audit.Event) error {
	event.Actor = envelope.Actor{Kind: envelope.ActorSystem, ID: actorID}
	err := e.auditor.Write(event)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAuditFailed, err)
	}
	return nil
}
