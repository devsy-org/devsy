package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const osWindows = "windows"

// uniqueConnID returns a short random hex connID so parallel test binaries
// (e.g. goreleaser running pre-hook tests for multiple targets at once)
// don't collide on the shared runtime-dir flock. Kept short because macOS
// UNIX_PATH_MAX is only 104 bytes and the runtime dir prefix is already
// ~50 bytes there.
func uniqueConnID(t *testing.T) string {
	t.Helper()
	var b [4]byte
	_, err := rand.Read(b[:])
	require.NoError(t, err)
	return "t" + hex.EncodeToString(b[:])
}

func TestSetupConnectionAgentListener_HappyPath(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("unix socket based test")
	}

	l, socketDir, err := setupConnectionAgentListener(uniqueConnID(t))
	require.NoError(t, err)
	require.NotNil(t, l)
	t.Cleanup(func() {
		_ = l.Close()
		cleanupAgentSocketDir(socketDir)
	})

	addr := l.Addr().String()
	assert.NotEmpty(t, addr, "listener should have an address")
	assert.True(
		t,
		strings.HasPrefix(addr, socketDir+string(os.PathSeparator)) ||
			filepath.Dir(addr) == socketDir,
		"socket %q should live under socketDir %q",
		addr,
		socketDir,
	)

	info, statErr := os.Stat(socketDir)
	require.NoError(t, statErr)
	assert.True(t, info.IsDir(), "socketDir should be a directory")

	assert.NoError(t, l.Close())
}

func TestCleanupAgentSocketDir(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("unix socket based test")
	}

	t.Run("removes_existing_dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cleanup-target")
		require.NoError(t, os.MkdirAll(dir, 0o750))

		// Drop a file inside to make sure RemoveAll actually clears it.
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sock"), []byte("x"), 0o600))

		cleanupAgentSocketDir(dir)

		_, err := os.Stat(dir)
		assert.True(t, os.IsNotExist(err), "directory should be gone, stat err=%v", err)
	})

	t.Run("empty_path_is_noop", func(t *testing.T) {
		// Must not panic.
		cleanupAgentSocketDir("")
	})

	t.Run("nonexistent_path_is_noop", func(t *testing.T) {
		// Must not panic / explode; os.RemoveAll returns nil for nonexistent.
		cleanupAgentSocketDir(filepath.Join(t.TempDir(), "does-not-exist"))
	})
}

func TestCheckAgentSocketPathLen_Boundary(t *testing.T) {
	dirFor := func(pathLen int) string {
		suffixLen := len(string(os.PathSeparator)) + len(agentListenFile)
		return strings.Repeat("a", pathLen-suffixLen)
	}

	assert.NoError(t, checkAgentSocketPathLen(dirFor(maxAgentSocketPath-1)),
		"path of maxAgentSocketPath-1 must be accepted")
	assert.Error(t, checkAgentSocketPathLen(dirFor(maxAgentSocketPath)),
		"path of exactly maxAgentSocketPath must be rejected (kernel returns EINVAL)")
	assert.Error(t, checkAgentSocketPathLen(dirFor(maxAgentSocketPath+1)),
		"path over maxAgentSocketPath must be rejected")
}

func TestSetupConnectionAgentListener_BadRuntimeDir(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("unix socket based test")
	}

	// linuxPathManager.RuntimeDir derives from os.TempDir(), which honors
	// TMPDIR. Point it under a non-directory path so MkdirAll fails. On
	// darwin, os.TempDir() may not honor TMPDIR in the same way; in that
	// case the test still exercises a read-only parent and should fail.
	//
	// /dev/null is a character device, so attempting to create a directory
	// underneath it will always fail with ENOTDIR.
	t.Setenv("TMPDIR", "/dev/null/definitely-not-a-dir")

	l, socketDir, err := setupConnectionAgentListener(uniqueConnID(t))
	if err == nil {
		// Some platforms (notably darwin) ignore TMPDIR for the
		// confstr-derived temp dir. Clean up and skip.
		_ = l.Close()
		cleanupAgentSocketDir(socketDir)
		t.Skip("platform does not honor TMPDIR for temp dir resolution")
	}
	assert.Nil(t, l)
	assert.Empty(t, socketDir)
}

func TestNewConnAgentState_LifecycleAndSockPath(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("unix socket based test")
	}

	state, err := newConnAgentState(uniqueConnID(t))
	require.NoError(t, err)
	require.NotNil(t, state)

	assert.Equal(t, state.listener.Addr().String(), state.sockPath(),
		"sockPath must mirror listener.Addr()")
	assert.NotEmpty(t, state.socketDir)

	state.close()
	_, statErr := os.Stat(state.socketDir)
	assert.True(
		t,
		os.IsNotExist(statErr),
		"socketDir should be gone after close, stat err=%v",
		statErr,
	)

	// close on a nil receiver must be safe.
	var nilState *connAgentState
	nilState.close()
}

func useShortSocketRoot(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == osWindows {
		t.Skip("unix sockets and /tmp are not available on Windows")
	}
	short, err := os.MkdirTemp("/tmp", "s") //nolint:usetesting // macOS socket paths are short
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	previous := shortSocketRoot
	shortSocketRoot = short
	t.Cleanup(func() { shortSocketRoot = previous })
	return short
}

func useLongHome(t *testing.T) {
	t.Helper()
	home := filepath.Join(t.TempDir(), strings.Repeat("long-home-", 10))
	require.NoError(t, os.MkdirAll(home, 0o700))
	t.Setenv(config.EnvHome, home)
}

func TestLongHomeFallsBackToShortAgentSocket(t *testing.T) {
	short := useShortSocketRoot(t)
	useLongHome(t)

	for name, listen := range map[string]func() (net.Listener, string, error){
		"connection": func() (net.Listener, string, error) {
			return setupConnectionAgentListener(uniqueConnID(t))
		},
		"reused": func() (net.Listener, string, error) { return setupAgentListener("reuse") },
	} {
		listener, dir, err := listen()
		require.NoError(t, err, name)
		assert.Equal(t, short, filepath.Dir(dir), name)
		assert.Less(t, len(listener.Addr().String()), maxAgentSocketPath, name)
		require.NoError(t, listener.Close())
		releaseAgentDirLock(dir)
	}

	SweepStaleAgentSockets()

	left, err := filepath.Glob(filepath.Join(short, agentSocketDirPrefix+"*"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestFailedLockLeavesNoShortSocketDir(t *testing.T) {
	short := useShortSocketRoot(t)
	useLongHome(t)
	previous := lockAgentDir
	lockAgentDir = func(string) error { return errors.New("no lock") }
	t.Cleanup(func() { lockAgentDir = previous })

	_, _, err := setupConnectionAgentListener(uniqueConnID(t))
	require.Error(t, err)

	left, err := os.ReadDir(short)
	require.NoError(t, err)
	assert.Empty(t, left)
}
