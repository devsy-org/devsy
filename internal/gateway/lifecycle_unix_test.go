//go:build !windows

package gateway

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/gofrs/flock"
	"github.com/stretchr/testify/require"
)

// groupChild is a sleeping process in its own group with a verifiable ref.
type groupChild struct {
	ref    command.ProcessRef
	exited chan struct{}
}

func (c *groupChild) running() bool {
	select {
	case <-c.exited:
		return false
	default:
		return true
	}
}

func startGroupChild(t *testing.T) *groupChild {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	identity, err := command.ProcessTreeIdentity(cmd.Process.Pid)
	if err != nil || identity == "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Skip("no strong process identity on this platform")
	}
	c := &groupChild{
		exited: make(chan struct{}),
		ref: command.ProcessRef{
			PID: cmd.Process.Pid, TreeKind: command.ProcessTreeUnixGroup,
			TreeID: strconv.Itoa(cmd.Process.Pid), Identity: identity,
		},
	}
	var once sync.Once
	go func() {
		_ = cmd.Wait()
		once.Do(func() { close(c.exited) })
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-c.exited
	})

	return c
}

func holdWorkerLock(t *testing.T, store *Store) {
	t.Helper()
	l := flock.New(store.path(workerLockFile))
	ok, err := l.TryLock()
	require.NoError(t, err)
	require.True(t, ok)
	t.Cleanup(func() { _ = l.Unlock() })
}

func waitExited(t *testing.T, c *groupChild) bool {
	t.Helper()
	select {
	case <-c.exited:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

func TestWaitReadyAbortsOnlyTheWorkerThisStartLaunched(t *testing.T) {
	e := newWorkerEnv(t)
	child := startGroupChild(t)
	holdWorkerLock(t, e.store) // alive, with no control endpoint to answer
	save := func(launchID string) {
		require.NoError(t, e.store.SaveWorker(WorkerState{
			GatewayID: e.ctl.gatewayID(), Process: child.ref, LaunchID: launchID,
			Status: WorkerListening,
		}))
	}
	save("someone-elses")
	wait := func(l *launched) error {
		_, err := e.ctl.waitReady(context.Background(), l, 300*time.Millisecond)

		return err
	}

	// A repeated Start launched nothing, so a timeout terminates nothing.
	require.ErrorContains(t, wait(nil), "not ready")
	require.True(t, child.running(), "a Start that did not launch must not terminate")

	// A launch that is not the saved one never touches the saved process.
	require.ErrorContains(t, wait(&launched{id: "mine", ref: child.ref}), "not ready")
	require.True(t, child.running(), "a different saved launch ID is left alone")

	// The launch this Start made is terminated.
	save("mine")
	require.ErrorContains(t, wait(&launched{id: "mine", ref: child.ref}), "not ready")
	require.True(t, waitExited(t, child), "the worker this Start launched is terminated")
}

func TestWaitReadyProbeStopsAtTheReadinessBudget(t *testing.T) {
	e := newWorkerEnv(t)
	holdWorkerLock(t, e.store)
	ln, err := e.store.listenControl()
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() }) // accepted, never answered
		}
	}()

	start := time.Now()
	_, err = e.ctl.waitReady(context.Background(), nil, 300*time.Millisecond)

	require.ErrorContains(t, err, "not ready")
	require.Less(t, time.Since(start), 5*time.Second, "the probe I/O timeout is 15s")
	require.False(t, errors.Is(err, context.DeadlineExceeded))
}

func TestStopWaitsForTheSavedProcessNotOnlyTheLock(t *testing.T) {
	e := newWorkerEnv(t)
	child := startGroupChild(t)
	// The lock is free, as it is just after a worker releases it, but the
	// process named in the saved state has not finished exiting.
	require.NoError(t, e.store.SaveWorker(WorkerState{
		GatewayID: e.ctl.gatewayID(), Process: child.ref, Status: WorkerStopped,
	}))

	require.False(t, e.ctl.waitExit(context.Background(), 300*time.Millisecond),
		"a live saved process is not a stopped worker")

	require.NoError(t, syscall.Kill(-child.ref.PID, syscall.SIGKILL))
	require.True(t, waitExited(t, child))
	require.True(t, e.ctl.waitExit(context.Background(), 5*time.Second))
}

// A Start that finishes between Stop's wait and its forced stop owns the
// worker it launched. Stop must not terminate that replacement, which would
// leave the gateway enabled with no worker.
func TestStopNeverTerminatesAReplacementLaunchedAfterItsWait(t *testing.T) {
	e := newWorkerEnv(t)
	ctx := context.Background()
	old := startGroupChild(t)
	replacement := startGroupChild(t)
	id := e.ctl.gatewayID()
	// The old worker's process outlives the wait, so Stop reaches its forced stop.
	require.NoError(t, e.store.SaveWorker(WorkerState{
		GatewayID: id, Process: old.ref, LaunchID: "old", Status: WorkerStopped,
	}))
	e.ctl.beforeForceStop = func() {
		_, err := e.ctl.Mutate(ctx, setEnabled(true))
		require.NoError(t, err)
		require.NoError(t, e.store.SaveWorker(WorkerState{
			GatewayID: id, Process: replacement.ref, LaunchID: "new", Status: WorkerListening,
		}))
	}

	require.NoError(t, e.ctl.Stop(ctx, 300*time.Millisecond))

	require.True(t, replacement.running(), "Stop must not terminate a worker it did not wait on")
	require.True(t, e.ctl.enabled(), "the Start that superseded Stop keeps the gateway enabled")
}

func (s *WorkerSuite) TestStopUnreachableSerializesStartThroughPolicyWrite() {
	s.useTempHome()
	e := newWorkerEnv(s.T())
	child := startGroupChild(s.T())
	s.teardownWorker(e)
	s.Require().NoError(e.store.SaveWorker(WorkerState{
		GatewayID: e.ctl.gatewayID(), Process: child.ref, LaunchID: "unreachable",
		Status: WorkerListening,
	}))
	s.T().Setenv("GATEWAY_HELPER_DIR", e.store.Dir())
	opts := StartOptions{Executable: os.Args[0], Args: []string{helperWorkerRunArg}}

	// A missing control endpoint forces termination. Keep the worker lock
	// held after the process exits to pause Stop in its exit check.
	releaseWorker, err := e.ctl.holdWorkerLock()
	s.Require().NoError(err)
	policyWritten, releaseWrite := pauseAfterPolicyWrite(s.T(), e.store)
	ctx := s.T().Context()
	stopped := make(chan struct{})
	var stopErr error
	go func() {
		defer close(stopped)
		stopErr = e.ctl.Stop(ctx, 5*time.Second)
	}()
	defer func() {
		releaseWorker()
		releaseWrite()
		<-stopped
	}()

	s.Require().True(waitExited(s.T(), child), "Stop must terminate the saved worker")
	requireStartWaitsForStop(s.T(), e.ctl, opts, "while Stop waits for the worker lock")
	releaseWorker()

	select {
	case <-policyWritten:
	case <-stopped:
		s.Require().FailNow("Stop returned before writing the policy", "%v", stopErr)
	case <-time.After(5 * time.Second):
		s.Require().FailNow("Stop did not write the policy")
	}
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.False(p.Gateway.Enabled, "Stop wrote enabled=false")
	requireStartWaitsForStop(s.T(), e.ctl, opts, "while the policy write is in progress")
	releaseWrite()
	<-stopped
	s.Require().NoError(stopErr)

	restarted, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err)
	s.Equal(WorkerListening, restarted.Status)
	s.True(e.ctl.enabled())
	s.Require().NoError(e.ctl.Stop(ctx, 5*time.Second))
}

func pauseAfterPolicyWrite(t *testing.T, store *Store) (<-chan struct{}, func()) {
	t.Helper()
	written := make(chan struct{})
	released := make(chan struct{})
	pause := sync.OnceFunc(func() {
		close(written)
		<-released
	})
	write := atomicWrite
	atomicWrite = func(path string, data []byte, perm os.FileMode) error {
		err := write(path, data, perm)
		if err == nil && path == store.path(policyFileName) {
			pause()
		}

		return err
	}
	t.Cleanup(func() { atomicWrite = write })

	return written, sync.OnceFunc(func() { close(released) })
}

func requireStartWaitsForStop(t *testing.T, ctl *Controller, opts StartOptions, phase string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := ctl.Start(ctx, opts)
	require.ErrorIs(t, err, context.DeadlineExceeded, phase)
	require.ErrorContains(t, err, "another gateway start is in progress", phase)
}
