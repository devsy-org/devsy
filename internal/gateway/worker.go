package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	"github.com/gofrs/flock"
	"golang.org/x/crypto/ssh"
)

const (
	workerLockFile           = "worker.lock"
	workerLockWait           = 2 * time.Second
	defaultReconcileInterval = 30 * time.Second
)

// WorkerOptions configures a Worker.
type WorkerOptions struct {
	Store    *Store
	Backend  Backend
	Resolver Resolver
	Limits   Limits

	// ReconcileInterval is how often the worker polls the policy file and
	// the workspace records. Revocation through the control transport does
	// not wait for it; a deletion made elsewhere is noticed on the next pass,
	// later if a lookup is slow or fails. Default 30 seconds.
	ReconcileInterval time.Duration

	// LaunchID is the supervisor's ID for this process. It defaults to the
	// value in LaunchIDEnv.
	LaunchID string

	// KeepAlive overrides server keepalive settings (tests).
	KeepAlive ServerOptions
}

// Worker is the foreground process behind `gateway serve`. It owns the
// listener, applies policy changes and answers the control transport.
type Worker struct {
	opts  WorkerOptions
	store *Store

	lock *flock.Flock
	srv  *Server
	slot *listenerSlot
	ctl  *controlServer

	// reconcileStop cancels the reconcile loop and reconcileDone reports that
	// it, and any lookup it started, has returned.
	reconcileStop context.CancelFunc
	reconcileDone chan struct{}

	mu        sync.Mutex
	policy    *Policy
	applied   uint64
	started   time.Time
	launchID  string
	bindError string
	// closing is set, under mu, once the worker has committed to exit. From
	// then on a mutation is refused, because nothing would enforce it.
	closing bool

	// stop holds at most one pending stop request. wait confirms it against
	// the policy before it commits to exit.
	stop chan struct{}
}

// NewWorker returns a Worker. Store and Backend are required.
func NewWorker(opts WorkerOptions) (*Worker, error) {
	if opts.Store == nil || opts.Backend == nil {
		return nil, errors.New("gateway worker needs a store and a backend")
	}
	if opts.ReconcileInterval <= 0 {
		opts.ReconcileInterval = defaultReconcileInterval
	}
	if opts.LaunchID == "" {
		opts.LaunchID = os.Getenv(LaunchIDEnv)
	}

	return &Worker{
		opts: opts, store: opts.Store, launchID: opts.LaunchID, stop: make(chan struct{}, 1),
	}, nil
}

// Run serves until ctx ends or the gateway is disabled. It reloads the
// persisted policy before listening, so a restart never serves stale grants.
func (w *Worker) Run(ctx context.Context) error {
	return w.run(ctx, nil)
}

// Mutate applies one change: it persists atomically, applies the result to
// the live server, closes revoked connections and returns the generation the
// worker now enforces. The caller may treat that as the acknowledgement.
func (w *Worker) Mutate(ctx context.Context, m Mutation) (MutationResult, uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closing {
		return MutationResult{}, 0, ErrWorkerStopping
	}
	var res MutationResult
	apply := func(p *Policy) (bool, error) {
		r, changed, err := m.Apply(p, time.Now())
		res = r

		return changed, err
	}
	next, err := w.persist(ctx, m, apply)
	if err != nil {
		return res, 0, err
	}
	w.adopt(next)

	return res, w.applied, nil
}

func (w *Worker) run(ctx context.Context, ready chan<- struct{}) error {
	if err := w.acquire(ctx); err != nil {
		return err
	}
	defer w.release()
	if err := w.start(ctx); err != nil {
		w.shutdown(w.failureStatus())

		return err
	}
	if ready != nil {
		close(ready)
	}
	w.wait(ctx)
	w.shutdown(WorkerStopped)

	return nil
}

func (w *Worker) acquire(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, workerLockWait)
	defer cancel()
	w.lock = flock.New(w.store.path(workerLockFile))
	ok, err := w.lock.TryLockContext(wait, lockPollInterval)
	if err != nil && (!errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
		return fmt.Errorf("lock gateway worker: %w", err)
	}
	if !ok {
		return errors.New("a gateway worker is already running for this Devsy home")
	}

	return nil
}

func (w *Worker) release() { _ = w.lock.Unlock() }

func (w *Worker) start(ctx context.Context) error {
	p, err := w.store.Load()
	if err != nil {
		return err
	}
	if !p.Gateway.Enabled {
		return errors.New("the gateway is disabled; run `devsy gateway start`")
	}
	hostKey, err := w.store.HostKey()
	if err != nil {
		return err
	}
	w.policy, w.applied, w.started = p, p.Gateway.Generation, time.Now()
	if err := w.buildServer(hostKey); err != nil {
		return err
	}
	if err := w.slot.Bind(p.Gateway.ListenAddress); err != nil {
		w.bindError = err.Error()
		w.publish()

		return err
	}

	return w.startControl(ctx)
}

func (w *Worker) buildServer(hostKey ssh.Signer) error {
	opts := w.opts.KeepAlive
	opts.HostKey, opts.Policy, opts.Backend, opts.Limits = hostKey, w.policy, w.opts.Backend, w.opts.Limits
	srv, err := NewServer(opts)
	if err != nil {
		return err
	}
	w.srv = srv
	w.slot = newListenerSlot(func(ln net.Listener) {
		go func() { _ = srv.Serve(ln) }()
	})

	return nil
}

func (w *Worker) startControl(ctx context.Context) error {
	ln, err := w.store.listenControl()
	if err != nil {
		return err
	}
	w.ctl = newControlServer(ln, w.handleControl)
	go w.ctl.serve(ctx)
	w.startReconcile(ctx)
	w.publish()

	return nil
}

// wait blocks until the worker must exit. A stop request is dropped when a
// mutation re-enabled the gateway after it was made, so a Start that overlaps
// a Stop keeps the worker it reached. Past that check the worker is committed
// to exit and Mutate refuses further changes.
func (w *Worker) wait(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stop:
			if w.commitStop() {
				return
			}
		}
	}
}

// commitStop marks the worker as exiting unless the gateway is enabled again.
func (w *Worker) commitStop() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.policy.Gateway.Enabled {
		return false
	}
	w.closing = true

	return true
}

// shutdown closes the listener, every connection and the control socket,
// then publishes the stopped state. It tolerates a partly started worker.
func (w *Worker) shutdown(final WorkerStatus) {
	// Refuse mutations first. The reconcile wait below can be long, and a
	// worker that is already leaving must not accept a Start's change or
	// look like a worker that will keep serving.
	w.mu.Lock()
	w.closing = true
	w.mu.Unlock()
	// A reconcile pass may still be inside a lookup. It must return before
	// the worker lock is released, or a late result could write the policy
	// after another worker took ownership.
	w.stopReconcile()
	if w.slot != nil {
		w.slot.Close()
	}
	if w.srv != nil {
		_ = w.srv.Close()
	}
	if w.ctl != nil {
		w.ctl.close()
	}
	w.mu.Lock()
	w.publishLocked(final)
	w.mu.Unlock()
}

// failureStatus keeps a bind failure visible after a failed start.
func (w *Worker) failureStatus() WorkerStatus {
	if w.bindError != "" {
		return WorkerBindFailed
	}

	return WorkerStopped
}

func (w *Worker) requestStop() {
	select {
	case w.stop <- struct{}{}:
	default:
	}
}

// persist writes the change. A listener move binds first and commits the
// policy only after the new endpoint is open.
func (w *Worker) persist(
	ctx context.Context,
	m Mutation,
	apply func(*Policy) (bool, error),
) (*Policy, error) {
	if m.Kind != MutConfigure || m.Listen == "" {
		return w.store.Update(ctx, apply)
	}
	if _, err := ParseListenAddress(m.Listen); err != nil {
		return nil, err
	}
	var next *Policy
	err := w.slot.Replace(m.Listen, func() error {
		var uerr error
		next, uerr = w.store.Update(ctx, apply)

		return uerr
	})
	if err != nil {
		w.noteBindState(err)

		return nil, err
	}
	w.bindError = ""

	return next, nil
}

func (w *Worker) noteBindState(err error) {
	if w.slot.Addr() == "" {
		w.bindError = err.Error()
	}
	w.publishLocked(w.currentStatus())
}

// adopt enforces p. The caller holds w.mu.
func (w *Worker) adopt(p *Policy) {
	w.policy = p
	w.applied = w.srv.ApplyPolicy(p)
	w.publishLocked(w.currentStatus())
	if !p.Gateway.Enabled {
		w.requestStop()
	}
}

func (w *Worker) currentStatus() WorkerStatus {
	if w.slot == nil || w.slot.Addr() == "" {
		return WorkerBindFailed
	}

	return WorkerListening
}

func (w *Worker) publish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.publishLocked(w.currentStatus())
}

func (w *Worker) publishLocked(status WorkerStatus) {
	if w.policy == nil {
		return
	}
	err := w.store.UpdateWorker(context.Background(), func(st *WorkerState) WorkerState {
		if st == nil {
			st = &WorkerState{}
		}
		st.GatewayID = w.policy.Gateway.ID
		st.LaunchID = w.launchID
		st.AppliedGeneration = w.applied
		st.StartedAt = w.started
		st.Status = status
		st.Error = w.bindError
		st.ListenAddress = ""
		if w.slot != nil {
			st.ListenAddress = w.slot.Addr()
		}

		return *st
	})
	if err != nil {
		log.Warnf("gateway worker could not save its state: %v", err)
	}
}

func (w *Worker) info() *WorkerInfo {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.infoLocked()
}

func (w *Worker) infoLocked() *WorkerInfo {
	addr := ""
	if w.slot != nil {
		addr = w.slot.Addr()
	}

	return &WorkerInfo{
		GatewayID:         w.policy.Gateway.ID,
		LaunchID:          w.launchID,
		Status:            w.currentStatus(),
		ListenAddress:     addr,
		AppliedGeneration: w.applied,
		PolicyGeneration:  w.policy.Gateway.Generation,
		StartedAt:         w.started,
		Error:             w.bindError,
	}
}

func (w *Worker) handleControl(ctx context.Context, req ControlRequest) ControlResponse {
	if req.GatewayID != w.info().GatewayID {
		return ControlResponse{Error: "gateway id mismatch"}
	}
	switch req.Op {
	case OpStatus:
		return ControlResponse{OK: true, Worker: w.info()}
	case OpConnections:
		return ControlResponse{OK: true, Connections: w.srv.Connections()}
	case OpDisconnect:
		if !w.srv.Disconnect(req.ConnectionID) {
			return ControlResponse{Error: "connection not found"}
		}

		return ControlResponse{OK: true, Worker: w.info()}
	case OpMutate:
		return w.handleMutate(ctx, req)
	default:
		return ControlResponse{Error: "unknown operation"}
	}
}

func (w *Worker) handleMutate(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Mutation == nil {
		return ControlResponse{Error: "mutation is required"}
	}
	res, _, err := w.Mutate(ctx, *req.Mutation)
	if err != nil {
		return ControlResponse{Error: err.Error()}
	}

	return ControlResponse{OK: true, Result: &res, Worker: w.info()}
}
