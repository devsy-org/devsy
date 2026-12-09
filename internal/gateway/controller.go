package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofrs/flock"
)

// Controller is the owner-side API over a Store and, when one runs, its
// worker. Every command goes through it, so a change reaches the live worker
// when there is one and the policy file only when there provably is none.
type Controller struct {
	Store *Store

	// afterStopWait runs in Stop between its wait and its forced stop. Tests
	// use it to place a Start exactly there.
	afterStopWait func()
}

// Outcome is the result of one mutation.
type Outcome struct {
	Result MutationResult
	// Applied is the policy generation the worker enforces after the change.
	// It is zero when no worker was running: the file changed and the next
	// start loads it.
	Applied          uint64
	PolicyGeneration uint64
	ViaWorker        bool
}

// ErrWorkerUnreachable means a worker holds its lock but its control
// endpoint did not answer, so the policy is not changed behind its back.
var ErrWorkerUnreachable = errors.New(
	"gateway worker is running but its control endpoint is unreachable",
)

// ErrWorkerStopping means a worker has committed to exit and refuses changes.
var ErrWorkerStopping = errors.New("the gateway worker is stopping")

// Mutate applies m through the worker when it runs, else to the policy file.
// A worker that has committed to exit refuses the change; Mutate then waits for
// it to leave and edits the policy file, so the change is never lost to it.
func (c *Controller) Mutate(ctx context.Context, m Mutation) (Outcome, error) {
	if id := c.gatewayID(); id != "" {
		out, reached, err := c.viaWorker(ctx, id, m)
		if errors.Is(err, ErrWorkerStopping) {
			return c.afterWorkerStop(ctx, m)
		}
		if reached {
			return out, err
		}

		return c.offline(ctx, m, err)
	}

	return c.offline(ctx, m, nil)
}

func joinUnreachable(err, dialErr error) error {
	if errors.Is(err, errWorkerLocked) {
		return fmt.Errorf("%w: %w", ErrWorkerUnreachable, dialErr)
	}

	return err
}

var errWorkerLocked = errors.New("worker lock is held")

// StatusInfo is the combined owner view.
type StatusInfo struct {
	Configured bool
	Policy     *Policy
	Persisted  *WorkerState
	// Worker is the live answer from the worker, nil when none answered.
	Worker *WorkerInfo
	// Alive is true when a worker holds its lock, answering or not.
	Alive bool
}

// Status reads the policy, the saved worker state and asks the worker.
func (c *Controller) Status(ctx context.Context) (StatusInfo, error) {
	var st StatusInfo
	p, err := c.Store.Load()
	if err != nil && !errors.Is(err, ErrNoPolicy) {
		return st, err
	}
	st.Configured, st.Policy = err == nil, p
	if st.Persisted, err = c.Store.LoadWorker(); err != nil {
		return st, err
	}
	if st.Alive, err = c.workerAlive(); err != nil {
		return st, err
	}
	if st.Alive && p != nil {
		st.Worker = c.liveInfo(ctx, p.Gateway.ID)
	}

	return st, nil
}

// Connections lists live connections. It needs a running worker.
func (c *Controller) Connections(ctx context.Context) ([]ConnInfo, error) {
	resp, err := c.call(ctx, ControlRequest{Op: OpConnections})
	if err != nil {
		return nil, err
	}

	return resp.Connections, nil
}

// Disconnect closes one live connection.
func (c *Controller) Disconnect(ctx context.Context, connectionID string) error {
	_, err := c.call(ctx, ControlRequest{Op: OpDisconnect, ConnectionID: connectionID})

	return err
}

func (c *Controller) afterWorkerStop(ctx context.Context, m Mutation) (Outcome, error) {
	if !c.waitExit(ctx, defaultStopTimeout) {
		return Outcome{}, ErrWorkerStopping
	}

	return c.offline(ctx, m, nil)
}

// gatewayID returns the configured gateway ID, or "" before configuration.
func (c *Controller) gatewayID() string {
	p, err := c.Store.Load()
	if err != nil {
		return ""
	}

	return p.Gateway.ID
}

// viaWorker sends the mutation. reached is false when no endpoint answered,
// which is the only case that may fall back to an offline edit; err is then
// the dial error.
func (c *Controller) viaWorker(
	ctx context.Context,
	id string,
	m Mutation,
) (Outcome, bool, error) {
	conn, dialErr := c.Store.dialControl(ctx)
	if dialErr != nil {
		return Outcome{}, false, dialErr
	}
	resp, err := callControl(ctx, conn, ControlRequest{Op: OpMutate, GatewayID: id, Mutation: &m})
	if err != nil {
		return Outcome{}, true, err
	}
	out := Outcome{ViaWorker: true}
	if resp.Result != nil {
		out.Result = *resp.Result
	}
	if resp.Worker != nil {
		out.Applied = resp.Worker.AppliedGeneration
		out.PolicyGeneration = resp.Worker.PolicyGeneration
	}

	return out, true, nil
}

// offline edits the policy file under the policy lock. It needs the worker
// lock too, which proves no worker is alive or starting.
func (c *Controller) offline(ctx context.Context, m Mutation, dialErr error) (Outcome, error) {
	unlock, err := c.holdWorkerLock()
	if err != nil {
		return Outcome{}, joinUnreachable(err, dialErr)
	}
	defer unlock()
	var res MutationResult
	p, err := c.Store.Update(ctx, func(p *Policy) (bool, error) {
		r, changed, aerr := m.Apply(p, time.Now())
		res = r

		return changed, aerr
	})
	if err != nil {
		return Outcome{}, err
	}

	return Outcome{Result: res, PolicyGeneration: p.Gateway.Generation}, nil
}

// holdWorkerLock takes the lock a running worker holds for its lifetime.
func (c *Controller) holdWorkerLock() (func(), error) {
	l := flock.New(c.Store.path(workerLockFile))
	ok, err := l.TryLock()
	if err != nil {
		return nil, fmt.Errorf("check for a running worker: %w", err)
	}
	if !ok {
		return nil, errWorkerLocked
	}

	return func() { _ = l.Unlock() }, nil
}

// workerAlive reports whether a worker holds its lock.
func (c *Controller) workerAlive() (bool, error) {
	unlock, err := c.holdWorkerLock()
	if errors.Is(err, errWorkerLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	unlock()

	return false, nil
}

// liveInfo asks the worker for its status. A failure is reported as nil, and
// the caller shows the worker as unreachable.
func (c *Controller) liveInfo(ctx context.Context, id string) *WorkerInfo {
	conn, err := c.Store.dialControl(ctx)
	if err != nil {
		return nil
	}
	resp, err := callControl(ctx, conn, ControlRequest{Op: OpStatus, GatewayID: id})
	if err != nil {
		return nil
	}

	return resp.Worker
}

func (c *Controller) call(ctx context.Context, req ControlRequest) (ControlResponse, error) {
	id := c.gatewayID()
	if id == "" {
		return ControlResponse{}, ErrNoPolicy
	}
	conn, err := c.Store.dialControl(ctx)
	if err != nil {
		return ControlResponse{}, fmt.Errorf("the gateway is not running: %w", err)
	}
	req.GatewayID = id

	return callControl(ctx, conn, req)
}
