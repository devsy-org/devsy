package command

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/gofrs/flock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testPathManager struct {
	config.PathManager
	runtimeDir string
}

func (t *testPathManager) RuntimeDir() (string, error) { return t.runtimeDir, nil }

func TestStartBackgroundRunsEveryTime(t *testing.T) {
	tmpDir := t.TempDir()
	config.SetPathManager(
		&testPathManager{PathManager: config.NewPathManager(), runtimeDir: tmpDir},
	)
	t.Cleanup(func() { config.ResetPathManager() })

	commandName := fmt.Sprintf("test.start-bg.%d", time.Now().UnixNano())

	callCount := 0
	createCmd := func() (*exec.Cmd, error) {
		callCount++
		return exec.Command("true"), nil
	}

	err := StartBackground(commandName, createCmd)
	require.NoError(t, err)
	assert.Equal(t, 1, callCount)

	err = StartBackground(commandName, createCmd)
	require.NoError(t, err)
	assert.Equal(t, 2, callCount, "StartBackground must invoke createCommand on every call")
}

func TestStartBackgroundOnceSkipsSecondCall(t *testing.T) {
	tmpDir := t.TempDir()
	config.SetPathManager(
		&testPathManager{PathManager: config.NewPathManager(), runtimeDir: tmpDir},
	)
	t.Cleanup(func() { config.ResetPathManager() })

	commandName := fmt.Sprintf("test.start-bg-once.%d", time.Now().UnixNano())

	callCount := 0
	createCmd := func() (*exec.Cmd, error) {
		callCount++
		return exec.Command("sleep", "5"), nil
	}

	err := StartBackgroundOnce(commandName, createCmd)
	require.NoError(t, err)
	assert.Equal(t, 1, callCount)

	err = StartBackgroundOnce(commandName, createCmd)
	require.NoError(t, err)
	assert.Equal(t, 1, callCount, "StartBackgroundOnce must skip when process is already running")
}

func TestSameListenHostRefusesAChangedAddress(t *testing.T) {
	record := filepath.Join(t.TempDir(), "ide.host")
	if err := sameListenHost("ide", record, "0.0.0.0"); err != nil {
		t.Fatalf("a server started before addresses were recorded: %v", err)
	}
	if err := sameListenHost("ide", record, "127.0.0.1"); err == nil {
		t.Fatal("expected a server on all interfaces to be refused")
	}
	if err := recordListenHost(record, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := sameListenHost("ide", record, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
}

func hostTestPaths(t *testing.T) (string, processPaths) {
	t.Helper()
	config.SetPathManager(
		&testPathManager{PathManager: config.NewPathManager(), runtimeDir: t.TempDir()},
	)
	t.Cleanup(func() { config.ResetPathManager() })
	name := fmt.Sprintf("test.start-on.%d", time.Now().UnixNano())
	paths, err := resolveProcessPaths(name)
	require.NoError(t, err)
	return name, paths
}

func TestStartBackgroundOnceOnWaitsForTheLockBeforeReporting(t *testing.T) {
	name, paths := hostTestPaths(t)
	sleep := func() (*exec.Cmd, error) { return exec.Command("sleep", "5"), nil }
	require.NoError(t, StartBackgroundOnceOn(name, "0.0.0.0", sleep))

	held := flock.New(paths.lockFile)
	require.NoError(t, held.Lock())
	release := time.AfterFunc(200*time.Millisecond, func() { _ = held.Unlock() })
	t.Cleanup(func() { release.Stop() })

	require.Error(t, StartBackgroundOnceOn(name, "127.0.0.1", sleep))
}

func TestStartBackgroundOnceOnDropsAnOldRecordBeforeLaunching(t *testing.T) {
	name, paths := hostTestPaths(t)
	record := paths.pidFile + hostRecordSuffix
	require.NoError(t, recordListenHost(record, "127.0.0.1"))
	missing := func() (*exec.Cmd, error) { return exec.Command("/nonexistent-ide"), nil }

	require.Error(t, StartBackgroundOnceOn(name, "0.0.0.0", missing))

	require.Error(t, sameListenHost(name, record, "127.0.0.1"))
}
