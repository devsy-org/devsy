package machinediagnostics

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	DefaultRuntimeDir      = "/run/devsy"
	RuntimeLockFileName    = "agent-daemon.lock"
	RuntimeLocatorFileName = "agent-daemon.json"
)

// RuntimePaths keeps the daemon's singleton lock and discovery metadata in the
// same runtime directory.
type RuntimePaths struct {
	LockPath    string
	LocatorPath string
}

func SystemRuntimePaths() RuntimePaths {
	return runtimePaths(DefaultRuntimeDir)
}

func UserRuntimePaths(userCacheDir func() (string, error)) (RuntimePaths, error) {
	cacheDir, err := userCacheDir()
	if err != nil {
		return RuntimePaths{}, fmt.Errorf("get user cache directory for daemon runtime: %w", err)
	}
	return runtimePaths(filepath.Join(cacheDir, "devsy")), nil
}

func runtimePaths(dir string) RuntimePaths {
	return RuntimePaths{
		LockPath:    filepath.Join(dir, RuntimeLockFileName),
		LocatorPath: filepath.Join(dir, RuntimeLocatorFileName),
	}
}

// EnsureRuntimeDir creates a private per-user runtime directory.
func EnsureRuntimeDir(path string) error {
	return os.MkdirAll(path, 0o750)
}

// EnsureSharedRuntimeDir creates a shared system runtime directory, repairing
// permissions on directories that predate it.
func EnsureSharedRuntimeDir(path string) error {
	if err := os.MkdirAll(path, 0o755); err != nil { //nolint:gosec // shared by all users
		return err
	}
	return os.Chmod(path, 0o755) //nolint:gosec // shared by all users
}

func ensureRuntimeDirForPath(path string) error {
	dir := filepath.Dir(path)
	if filepath.Clean(dir) == DefaultRuntimeDir {
		return EnsureSharedRuntimeDir(dir)
	}
	return EnsureRuntimeDir(dir)
}
