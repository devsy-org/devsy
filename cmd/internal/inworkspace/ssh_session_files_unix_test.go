//go:build !windows

package inworkspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func writeSessionFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), sessionFileMode))
}

func startWaitingSession(t *testing.T, base string, since time.Time) <-chan error {
	t.Helper()
	lock, ok := lockSessionFile(base + sessionLockSuffix)
	require.True(t, ok)
	t.Cleanup(func() { _ = lock.Close() })

	host := exec.CommandContext(context.Background(), "sleep", "60")
	require.NoError(t, host.Start())
	t.Cleanup(func() { _ = host.Process.Kill() })
	writeSessionFile(t, base+sessionPIDSuffix, strconv.Itoa(host.Process.Pid))
	writeSessionFile(t, base+sessionWaitingSuffix, "")
	require.NoError(t, os.Chtimes(base+sessionWaitingSuffix, since, since))

	ended := make(chan error, 1)
	go func() { ended <- host.Wait() }()
	return ended
}

func TestSweepRemovesFilesOfDeadSessions(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "dead")
	for _, suffix := range []string{sessionLockSuffix, sessionSocketSuffix, sessionPIDSuffix} {
		writeSessionFile(t, base+suffix, "1")
	}

	sweepSessions(dir, defaultSessionMaxWaiting)

	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, left)
}

func TestSweepEndsTheOldestWaitingSessionBeyondTheLimit(t *testing.T) {
	dir := t.TempDir()
	older := startWaitingSession(t, filepath.Join(dir, "older"), time.Now().Add(-time.Hour))
	newer := startWaitingSession(t, filepath.Join(dir, "newer"), time.Now())

	sweepSessions(dir, 1)

	select {
	case err := <-older:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the oldest waiting session was not ended")
	}
	select {
	case err := <-newer:
		t.Fatalf("the newest waiting session was ended too: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestStatSessionReadsTheSessionAfterTheCommandName(t *testing.T) {
	require.Equal(t, 866, statSession("892 (sleep) x) S 1 892 866 0 -1"))
	require.Equal(t, -1, statSession("garbage"))
}
