package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/gofrs/flock"
)

const (
	// LaunchIDEnv carries the launch ID from the supervisor to its worker, so
	// the worker reports it from its first answer on.
	LaunchIDEnv         = "DEVSY_GATEWAY_LAUNCH_ID"
	startLockFile       = "start.lock"
	defaultStartTimeout = 20 * time.Second
	defaultStopTimeout  = 10 * time.Second
	pollInterval        = 100 * time.Millisecond
	streamTailBytes     = 2048
)

// StartOptions says how to launch the detached worker.
type StartOptions struct {
	// Executable and Args are the `gateway serve` command line.
	Executable string
	Args       []string
	Env        []string
	Timeout    time.Duration
}

// WorkerProcessName scopes the supervised process name to one gateway
// directory, so separate Devsy homes never share a worker.
func WorkerProcessName(s *Store) string {
	sum := sha256.Sum256([]byte(s.Dir()))

	return "gateway-" + hex.EncodeToString(sum[:6])
}

// Start enables the gateway, launches the worker when none runs and waits
// for the worker itself to report that it is listening. Repeating it while
// a worker runs only returns that worker's state.
func (c *Controller) Start(ctx context.Context, opts StartOptions) (*WorkerInfo, error) {
	unlock, err := c.lockStart(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := c.Mutate(ctx, Mutation{Kind: MutSetEnabled, Enabled: true}); err != nil {
		return nil, err
	}
	alive, err := c.workerAlive()
	if err != nil {
		return nil, err
	}
	var l *launched
	if !alive {
		if l, err = c.launch(opts); err != nil {
			return nil, err
		}
	}

	return c.waitReady(ctx, l, opts.Timeout)
}

func (c *Controller) lockStart(ctx context.Context) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	l := flock.New(c.Store.path(startLockFile))
	ok, err := l.TryLockContext(ctx, lockPollInterval)
	if err != nil || !ok {
		return nil, fmt.Errorf("another gateway start is in progress: %w", err)
	}

	return func() { _ = l.Unlock() }, nil
}

// launched identifies the worker one Start launched.
type launched struct {
	id  string
	ref command.ProcessRef
}

// launch starts the detached worker and records its process reference. The
// launch ID reaches the worker through its environment, so the worker never
// reports an empty or older ID while the supervisor is still saving its own.
func (c *Controller) launch(opts StartOptions) (*launched, error) {
	if opts.Executable == "" {
		return nil, errors.New("worker executable is required")
	}
	gatewayID := c.gatewayID()
	launchID, err := randomHex(8)
	if err != nil {
		return nil, err
	}
	l := &launched{id: launchID}
	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	env = append(slices.Clone(env), LaunchIDEnv+"="+launchID)
	err = command.StartSupervisedBackground(command.SupervisedStartOptions{
		Name: WorkerProcessName(c.Store),
		OnStarted: func(ref command.ProcessRef) error {
			l.ref = ref

			return c.saveLaunch(gatewayID, launchID, ref)
		},
	}, func() (*exec.Cmd, error) {
		return &exec.Cmd{
			Path: opts.Executable,
			Args: append([]string{opts.Executable}, opts.Args...),
			Env:  env,
		}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("start gateway worker: %w", err)
	}

	return l, nil
}

// saveLaunch records the process reference. A worker of the same launch may
// already have published its state, which stays.
func (c *Controller) saveLaunch(gatewayID, launchID string, ref command.ProcessRef) error {
	return c.Store.UpdateWorker(context.Background(), func(st *WorkerState) WorkerState {
		if st == nil || st.LaunchID != launchID {
			st = &WorkerState{
				GatewayID: gatewayID, LaunchID: launchID,
				Status: WorkerStarting, StartedAt: time.Now(),
			}
		}
		st.Process = ref

		return *st
	})
}

// waitReady polls until the worker reports listening. A nil return from the
// launcher proves nothing about readiness.
func (c *Controller) waitReady(
	ctx context.Context,
	l *launched,
	timeout time.Duration,
) (*WorkerInfo, error) {
	if timeout <= 0 {
		timeout = defaultStartTimeout
	}
	deadline := time.Now().Add(timeout)
	budget, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	launchID := l.idOrEmpty()
	for {
		info, done, err := c.readyWithinBudget(budget, launchID)
		if done {
			return info, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if budget.Err() != nil {
			c.abortLaunch(l)

			return nil, fmt.Errorf(
				"the gateway worker was not ready after %s%s",
				timeout,
				c.streamHint(),
			)
		}
		select {
		case <-budget.Done():
		case <-time.After(pollInterval):
		}
	}
}

// readyWithinBudget probes once. Probes stop at the readiness budget, and an
// answer that arrives after it is not accepted.
func (c *Controller) readyWithinBudget(
	budget context.Context,
	launchID string,
) (*WorkerInfo, bool, error) {
	info, done, err := c.readyOnce(budget, launchID)

	return info, done && budget.Err() == nil, err
}

func (l *launched) idOrEmpty() string {
	if l == nil {
		return ""
	}

	return l.id
}

func (c *Controller) readyOnce(ctx context.Context, launchID string) (*WorkerInfo, bool, error) {
	id := c.gatewayID()
	if id != "" {
		if info := c.liveInfo(ctx, id); info != nil && matchesLaunch(info, launchID) {
			return c.judge(info)
		}
	}
	alive, err := c.workerAlive()
	if err == nil && !alive && c.launchGone(launchID) {
		return nil, true, c.exitedError()
	}

	return nil, false, nil
}

// launchGone reports positive evidence that the launched worker is not
// running. A worker that has not taken its lock yet is still starting.
func (c *Controller) launchGone(launchID string) bool {
	if launchID == "" {
		return true
	}
	st, err := c.Store.LoadWorker()
	if err != nil || st == nil || st.LaunchID != launchID {
		return false
	}

	return st.Status == WorkerStopped || st.Status == WorkerBindFailed || processGone(st.Process)
}

// savedProcessGone is true when no worker state names a live process. State
// that cannot be read counts as gone: the lock already says nobody serves.
func (c *Controller) savedProcessGone() bool {
	st, err := c.Store.LoadWorker()
	if err != nil || st == nil || st.Process.PID <= 0 {
		return true
	}

	return processGone(st.Process)
}

func processGone(ref command.ProcessRef) bool {
	if exited, err := command.ProcessExited(ref); err == nil && exited {
		return true
	}
	running, err := command.IsRunning(strconv.Itoa(ref.PID))

	return err == nil && !running
}

func matchesLaunch(info *WorkerInfo, launchID string) bool {
	return launchID == "" || info.LaunchID == launchID
}

func (c *Controller) judge(info *WorkerInfo) (*WorkerInfo, bool, error) {
	switch info.Status {
	case WorkerListening:
		return info, true, nil
	case WorkerBindFailed:
		return info, true, fmt.Errorf("the gateway could not bind its address: %s", info.Error)
	default:
		return nil, false, nil
	}
}

// exitedError explains a worker that left before it reported ready.
func (c *Controller) exitedError() error {
	st, _ := c.Store.LoadWorker()
	if st != nil && st.Status == WorkerBindFailed && st.Error != "" {
		return fmt.Errorf("the gateway could not bind its address: %s", st.Error)
	}

	return fmt.Errorf("the gateway worker exited before it was ready%s", c.streamHint())
}

// abortLaunch terminates the worker this Start launched when it never became
// ready. A Start that only found a running worker has nothing to abort, and a
// saved record of a different launch is never touched. The reference comes
// from the launch itself, so a recycled PID cannot match someone else.
func (c *Controller) abortLaunch(l *launched) {
	if l == nil || l.id == "" || l.ref.PID <= 0 {
		return
	}
	if st, _ := c.Store.LoadWorker(); st != nil && st.LaunchID != "" && st.LaunchID != l.id {
		return
	}
	_ = command.DefaultProcessController().Terminate(l.ref)
}

// terminateOwned terminates the worker the saved state names, after checking
// that the state belongs to this gateway and carries a process identity that
// can tell the worker from a recycled PID. It never signals a process that
// cannot be verified. It reports whether a worker was signalled.
func (c *Controller) terminateOwned() error {
	st, err := c.Store.LoadWorker()
	if err != nil {
		return err
	}
	id := c.gatewayID()
	switch {
	case st == nil || id == "" || st.GatewayID != id:
		return errors.New("no saved worker process belongs to this gateway")
	case st.Process.PID <= 0 || !verifiableRef(st.Process):
		return errors.New("the saved worker process cannot be verified")
	}

	return command.DefaultProcessController().Terminate(st.Process)
}

func verifiableRef(ref command.ProcessRef) bool {
	return ref.Identity != "" || ref.TreeKind == command.ProcessTreeWindowsJob && ref.TreeID != ""
}

// streamHint appends the worker's last output, which carries no secrets.
func (c *Controller) streamHint() string {
	path, err := config.DefaultPathManager().ProcessStreamsFile(WorkerProcessName(c.Store))
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path) //nolint:gosec // path comes from the path manager
	if err != nil || len(data) == 0 {
		return ""
	}
	if len(data) > streamTailBytes {
		data = data[len(data)-streamTailBytes:]
	}

	return ": " + string(data)
}

// Stop persists enabled=false, keeps every grant, waits for the worker to
// exit and terminates it only when it does not. Repeating it is harmless. A
// Start that re-enables the gateway while Stop waits supersedes it: the worker
// keeps running and Stop returns without terminating it.
//
// A worker that holds its lock but does not answer its control endpoint is
// terminated through its saved, verified process reference, and the setting
// is persisted once its lock is free. Without a verified reference Stop
// reports that the listener may still be active.
func (c *Controller) Stop(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultStopTimeout
	}
	target := stopTarget{enabled: c.enabled(), launchID: c.savedLaunchID()}
	_, err := c.Mutate(ctx, Mutation{Kind: MutSetEnabled, Enabled: false})
	if errors.Is(err, ErrWorkerUnreachable) {
		return c.stopUnreachable(ctx, timeout, err, target)
	}
	if err != nil {
		return err
	}
	launchID := c.savedLaunchID()
	if c.waitStopped(ctx, timeout) {
		return nil
	}
	if c.beforeForceStop != nil {
		c.beforeForceStop()
	}

	return c.forceStopWaited(ctx, timeout, launchID)
}

// savedLaunchID is the launch ID of the worker the saved state names.
func (c *Controller) savedLaunchID() string {
	if st, _ := c.Store.LoadWorker(); st != nil {
		return st.LaunchID
	}

	return ""
}

// stopTarget records the state before the first attempt to disable the gateway.
type stopTarget struct {
	enabled  bool
	launchID string
}

// forceStopWaited terminates the worker Stop waited on. It holds the start
// lock, so no Start launches a replacement between the checks and the
// signal, and it leaves the worker alone when a Start re-enabled the gateway
// or the saved launch is not the one Stop waited on.
func (c *Controller) forceStopWaited(
	ctx context.Context,
	timeout time.Duration,
	launchID string,
) error {
	unlock, err := c.lockStart(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if c.enabled() {
		return nil
	}
	if st, _ := c.Store.LoadWorker(); st != nil && st.LaunchID != launchID {
		return nil
	}

	return c.forceStop(ctx, timeout)
}

// waitStopped is waitExit that also ends when the gateway is enabled again.
func (c *Controller) waitStopped(ctx context.Context, timeout time.Duration) bool {
	return c.poll(ctx, timeout, func() bool { return c.workerGone() || c.enabled() })
}

func (c *Controller) enabled() bool {
	p, err := c.Store.Load()

	return err == nil && p.Gateway.Enabled
}

func (c *Controller) stopUnreachable(
	ctx context.Context,
	timeout time.Duration,
	unreachable error,
	target stopTarget,
) error {
	if c.beforeForceStop != nil {
		c.beforeForceStop()
	}
	unlock, err := c.lockStart(ctx)
	if err != nil {
		return fmt.Errorf("%w; the listener may still be active: %w", unreachable, err)
	}
	defer unlock()
	// An unreachable worker did not persist enabled=false. Only a transition
	// to enabled supersedes Stop when the launch has not changed.
	if c.savedLaunchID() != target.launchID || (!target.enabled && c.enabled()) {
		return nil
	}
	if err := c.forceStop(ctx, timeout); err != nil {
		return fmt.Errorf("%w; the listener may still be active: %w", unreachable, err)
	}
	_, err = c.Mutate(ctx, Mutation{Kind: MutSetEnabled, Enabled: false})

	return err
}

// forceStop terminates the verified worker and waits for its lock to free.
func (c *Controller) forceStop(ctx context.Context, timeout time.Duration) error {
	if err := c.terminateOwned(); err != nil {
		return err
	}
	if c.waitExit(ctx, timeout) {
		return nil
	}

	return errors.New("the gateway worker did not stop")
}

// waitExit waits for the worker lock to free and for the saved process to be
// gone. The lock frees before the process finishes exiting, and on Windows the
// worker's named job object lives until then, so an immediate start would fail.
func (c *Controller) waitExit(ctx context.Context, timeout time.Duration) bool {
	return c.poll(ctx, timeout, c.workerGone)
}

func (c *Controller) workerGone() bool {
	alive, err := c.workerAlive()

	return err == nil && !alive && c.savedProcessGone()
}

// poll runs done until it holds, the timeout passes or ctx ends.
func (c *Controller) poll(ctx context.Context, timeout time.Duration, done func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if done() {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(pollInterval)
	}
}
