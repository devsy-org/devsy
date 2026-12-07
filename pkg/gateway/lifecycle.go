package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/gofrs/flock"
)

const (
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
	launchID := ""
	if !alive {
		if launchID, err = c.launch(opts); err != nil {
			return nil, err
		}
	}

	return c.waitReady(ctx, launchID, opts.Timeout)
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

// launch starts the detached worker and records its process reference.
func (c *Controller) launch(opts StartOptions) (string, error) {
	if opts.Executable == "" {
		return "", errors.New("worker executable is required")
	}
	id := c.gatewayID()
	launchID, err := randomHex(8)
	if err != nil {
		return "", err
	}
	err = command.StartSupervisedBackground(command.SupervisedStartOptions{
		Name: WorkerProcessName(c.Store),
		OnStarted: func(ref command.ProcessRef) error {
			return c.Store.SaveWorker(WorkerState{
				GatewayID: id, Process: ref, LaunchID: launchID,
				Status: WorkerStarting, StartedAt: time.Now(),
			})
		},
	}, func() (*exec.Cmd, error) {
		return &exec.Cmd{
			Path: opts.Executable,
			Args: append([]string{opts.Executable}, opts.Args...),
			Env:  opts.Env,
		}, nil
	})
	if err != nil {
		return "", fmt.Errorf("start gateway worker: %w", err)
	}

	return launchID, nil
}

// waitReady polls until the worker reports listening. A nil return from the
// launcher proves nothing about readiness.
func (c *Controller) waitReady(
	ctx context.Context,
	launchID string,
	timeout time.Duration,
) (*WorkerInfo, error) {
	if timeout <= 0 {
		timeout = defaultStartTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		info, done, err := c.readyOnce(ctx, launchID)
		if done {
			return info, err
		}
		if time.Now().After(deadline) {
			c.abortLaunch()

			return nil, fmt.Errorf(
				"the gateway worker was not ready after %s%s",
				timeout,
				c.streamHint(),
			)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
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

// abortLaunch terminates a worker that never became ready. The saved
// process identity keeps a recycled PID from matching someone else.
func (c *Controller) abortLaunch() {
	st, _ := c.Store.LoadWorker()
	if st != nil && st.Process.PID > 0 {
		_ = command.DefaultProcessController().Terminate(st.Process)
	}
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
// exit and terminates it only when it does not. Repeating it is harmless.
func (c *Controller) Stop(ctx context.Context, timeout time.Duration) error {
	if _, err := c.Mutate(ctx, Mutation{Kind: MutSetEnabled, Enabled: false}); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultStopTimeout
	}
	if c.waitExit(ctx, timeout) {
		return nil
	}
	c.abortLaunch()
	if c.waitExit(ctx, timeout) {
		return nil
	}

	return errors.New("the gateway worker did not stop")
}

func (c *Controller) waitExit(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if alive, err := c.workerAlive(); err == nil && !alive {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(pollInterval)
	}
}
