//go:build !windows

package agentcontainer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRoot = "root"

func managedInfo(timeout string) *provider2.ContainerWorkspaceInfo {
	return &provider2.ContainerWorkspaceInfo{
		ContainerTimeout: timeout,
		LifecycleOwner:   provider2.ContainerLifecycleOwnerManagedDaemon,
	}
}

func publishOwner(t *testing.T) (*agentd.LifecycleOwner, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "devsy-lifecycle-cmd-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	owner, err := agentd.NewLifecycleOwner(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = owner.Close() })
	return owner, dir
}

func runLifecycleOwner(
	t *testing.T,
	owner *agentd.LifecycleOwner,
	dir string,
) *agentd.LifecycleMonitor {
	t.Helper()
	monitor := &agentd.LifecycleMonitor{}
	loop := &agentd.LifecycleLoop{
		Owner: owner, Monitor: monitor, ActivityPath: filepath.Join(dir, "activity"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- loop.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			assert.ErrorIs(t, err, agentd.ErrLifecycleOwnerMissing)
		}
	})
	return monitor
}

func TestBeginLifecycleSuspendsThenReadyArmsSameOwner(t *testing.T) {
	owner, dir := publishOwner(t)
	monitor := runLifecycleOwner(t, owner, dir)
	monitor.ArmNow(time.Minute, time.Now())

	h, err := beginLifecycle(
		context.Background(), dir, managedInfo("1m"), config.ShutdownActionStopContainer,
	)
	require.NoError(t, err)
	require.NotNil(t, h)
	defer h.close()
	assert.False(t, monitor.Evaluate(time.Now().Add(time.Hour), time.Time{}, nil).Expired,
		"setup is suspended before beginLifecycle returns")

	require.NoError(t, h.ready())

	assert.True(t, monitor.Evaluate(time.Now().Add(time.Hour), time.Time{}, nil).Expired,
		"ready has re-armed the timer before returning")
}

func TestLifecycleFailureReleasesSuspension(t *testing.T) {
	owner, dir := publishOwner(t)
	monitor := runLifecycleOwner(t, owner, dir)
	h, err := beginLifecycle(context.Background(), dir, managedInfo("1m"), "")
	require.NoError(t, err)
	defer h.close()
	assert.False(t, monitor.Evaluate(time.Now().Add(time.Hour), time.Time{}, nil).Expired)

	h.fail()

	assert.True(t, monitor.Evaluate(time.Now().Add(time.Hour), time.Time{}, nil).Expired,
		"failed setup releases the suspension")
}

func TestBeginLifecycleMissingOwnerWithTimeoutIsMigrationError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	h, err := beginLifecycle(ctx, filepath.Join(t.TempDir(), "absent"), managedInfo("1m"), "")

	assert.Nil(t, h)
	require.Error(t, err)
	assert.ErrorIs(t, err, agentd.ErrLifecycleOwnerMissing)
}

func TestBeginLifecycleRequiresManagedOwnerEvenWithoutTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	h, err := beginLifecycle(ctx, filepath.Join(t.TempDir(), "absent"), managedInfo(""), "")

	assert.ErrorIs(t, err, agentd.ErrLifecycleOwnerMissing)
	assert.Nil(t, h)
}

func TestBeginLifecycleIgnoresUnmanagedContainers(t *testing.T) {
	h, err := beginLifecycle(
		context.Background(),
		filepath.Join(t.TempDir(), "absent"),
		&provider2.ContainerWorkspaceInfo{ContainerTimeout: "1m"},
		"",
	)

	assert.NoError(t, err)
	assert.Nil(t, h)
}

func TestStartContainerDaemonNeverSpawnsSecondOwnerForManagedContainers(t *testing.T) {
	cmd := &SetupContainerCmd{}

	err := cmd.startContainerDaemon(managedInfo("1m"), config.ShutdownActionStopContainer)

	assert.NoError(t, err)
}

func TestDaemonExitCode(t *testing.T) {
	assert.Equal(t, 0, daemonExitCode(nil))
	assert.Equal(t, 0, daemonExitCode(agentd.ErrInactivityExpired), "expiry is a normal shutdown")
	assert.Equal(t, 0, daemonExitCode(errors.Join(agentd.ErrInactivityExpired)))
	assert.Equal(t, 1, daemonExitCode(errors.New("SSH server exited abnormally")))
}

func TestLoadConfigCLITimeoutOverridesStoredConfig(t *testing.T) {
	stored, err := agentd.EncodeDaemonConfig(
		&agentd.DaemonConfig{Timeout: "5m", ShutdownAction: "none"},
	)
	require.NoError(t, err)
	t.Setenv("DEVSY_WORKSPACE_DAEMON_CONFIG", stored)
	cmd := &DaemonCmd{Config: &agentd.DaemonConfig{Timeout: "30s"}}

	require.NoError(t, cmd.loadConfig())

	assert.Equal(t, "30s", cmd.Config.Timeout)
	assert.Equal(t, "none", cmd.Config.ShutdownAction)
}

func TestManagedLoopStartsUnarmedUntilSetup(t *testing.T) {
	// The runtime dir is fixed in production, so only the unmanaged branch is
	// observable without root; managed arming is covered by the monitor tests.
	cmd := &DaemonCmd{Config: &agentd.DaemonConfig{}}

	loop, err := cmd.newLifecycleLoop(0)
	assert.NoError(t, err)
	assert.Nil(t, loop, "no timeout and no managed owner means no loop")

	loop, err = cmd.newLifecycleLoop(time.Minute)
	require.NoError(t, err)
	require.NotNil(t, loop)
	assert.Nil(t, loop.Owner)
}

func TestSetupConnectionLossCancelsProtectedWork(t *testing.T) {
	owner, dir := publishOwner(t)
	monitor := runLifecycleOwner(t, owner, dir)
	h, err := beginLifecycle(context.Background(), dir, managedInfo("1m"), "")
	require.NoError(t, err)
	defer h.close()

	require.NoError(t, owner.Close())

	select {
	case <-h.ctx.Done():
		assert.ErrorIs(t, context.Cause(h.ctx), agentd.ErrLifecycleOwnerMissing)
	case <-time.After(time.Second):
		t.Fatal("setup continued after its protection connection was lost")
	}
	require.Eventually(t, func() bool {
		return monitor.Evaluate(time.Now().Add(time.Hour), time.Time{}, nil).Expired
	}, time.Second, time.Millisecond)
}

func TestBeginLifecycleRequiresAcknowledgementBeforeReturningSetup(t *testing.T) {
	_, dir := publishOwner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	h, err := beginLifecycle(ctx, dir, managedInfo("1m"), "")

	assert.ErrorIs(t, err, agentd.ErrLifecycleOwnerMissing)
	assert.Nil(t, h)
}

func readyPath(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, envWorkerReadyFile+"="); ok {
			return v
		}
	}
	t.Fatal("the worker must be told where to report")
	return ""
}

func TestWorkerReadinessWaitsForSpawnedWorkerRegistration(t *testing.T) {
	workers, err := newWorkerReadiness()
	require.NoError(t, err)
	defer workers.close()
	cmd := &exec.Cmd{}
	require.NoError(t, workers.launch("post-attach", func(prepare func(*exec.Cmd)) error {
		prepare(cmd)
		return nil
	}))
	path := readyPath(t, cmd)

	shortCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	require.ErrorContains(t, workers.wait(shortCtx), "post-attach did not register")

	t.Setenv(envWorkerReadyFile, path)
	signalWorkerReady()

	require.NoError(t, workers.wait(context.Background()))
	assert.Empty(t, os.Getenv(envWorkerReadyFile), "hooks must not inherit the marker path")
}

func TestWorkerReadinessIsNoopForUnmanagedContainers(t *testing.T) {
	var workers *workerReadiness
	cmd := &exec.Cmd{}

	err := workers.launch("deferred-hooks", func(prepare func(*exec.Cmd)) error {
		prepare(cmd)
		return nil
	})

	require.NoError(t, err)
	assert.Empty(t, cmd.Env)
	require.NoError(t, workers.wait(context.Background()))
	workers.close()
}

func TestWorkerReadinessDoesNotAwaitFailedOrSkippedLaunches(t *testing.T) {
	workers, err := newWorkerReadiness()
	require.NoError(t, err)
	defer workers.close()
	launchErr := errors.New("start process")

	err = workers.launch("deferred-hooks", func(prepare func(*exec.Cmd)) error {
		prepare(&exec.Cmd{})
		return launchErr
	})
	require.ErrorIs(t, err, launchErr)
	require.NoError(t, workers.launch("post-attach", func(func(*exec.Cmd)) error {
		return nil
	}), "a worker that was already running registers on its own")

	require.NoError(t, workers.wait(context.Background()),
		"neither a failed nor a skipped launch may be awaited")
}

func TestWorkerReadinessRejectsMarkerOutsideReadinessDir(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "ready")
	t.Setenv(envWorkerReadyFile, outside)

	signalWorkerReady()

	assert.NoFileExists(t, outside)
}
