package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrInvalidPathElement is returned for an ID or name that cannot be used as a
// single path element.
var ErrInvalidPathElement = errors.New("invalid path element")

// ValidatePathElement rejects a name that would make a path leave its parent:
// anything containing a path separator, "." or "..". Empty names are accepted;
// callers that require an ID check for emptiness themselves.
func ValidatePathElement(name string) error {
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("%w: %q must not contain path separators or be a dot segment",
			ErrInvalidPathElement, name)
	}
	return nil
}

// joinUnder returns elems joined beneath the directory produced by parent.
// Every elem must be a single path element. A parent error is returned
// unchanged.
func joinUnder(parent func() (string, error), elems ...string) (string, error) {
	for _, elem := range elems {
		if err := ValidatePathElement(elem); err != nil {
			return "", err
		}
	}

	dir, err := parent()
	if err != nil {
		return "", err
	}

	return filepath.Join(append([]string{dir}, elems...)...), nil
}

// PathManager centralises filesystem paths. Layout:
//
//	ConfigDir()/DataDir()  (same directory today; both may be $DEVSY_HOME)
//	├── config.yaml                        (ConfigFilePath, stamped with Config.SchemaVersion)
//	└── contexts/<context>/                (ContextDir)
//	    ├── workspaces/<id>/{agent,logs}    (WorkspaceDir, WorkspaceAgentDir, WorkspaceLogDir)
//	    ├── contents/<id>                   (WorkspaceContentsDir/WorkspaceContentDir - parent never removed)
//	    ├── machines/<id>                   (MachineDir)
//	    ├── providers/<name>/{binaries,daemon} (ProviderDir)
//	    ├── pro_instances/<id>              (PlatformInstanceDir)
//	    └── locks/                          (LocksDir)
//	DataDir()/gateway/                      (GatewayDir, owner-only)
//	CacheDir()                              (default $HOME/.cache/devsy, or $DEVSY_HOME/cache when set)
//	├── agents/, providers/, features/<hash>/, platform/, keys/
//	StateDir()                              (default under DataDir()/state)
//	RuntimeDir()                            (default under DataDir()/run on darwin,
//	                                         OS temp dir on linux; see pathmanager_darwin.go / pathmanager_linux.go)
type PathManager interface {
	// Top-level XDG category directories.
	ConfigDir() (string, error)
	DataDir() (string, error)
	CacheDir() (string, error)
	StateDir() (string, error)
	RuntimeDir() (string, error)

	// SystemBinDir is a directory on the user's PATH where standalone tool
	// binaries (e.g. a git-lfs release fallback) can be installed.
	SystemBinDir() (string, error)

	// Config paths.
	ConfigFilePath() (string, error)

	// Data sub-paths (context-relative).
	ContextDir(context string) (string, error)
	WorkspacesDir(context string) (string, error)
	WorkspaceDir(context, workspaceID string) (string, error)
	WorkspaceAgentDir(context, workspaceID string) (string, error)
	WorkspaceContentsDir(context string) (string, error)
	WorkspaceContentDir(context, workspaceID string) (string, error)
	WorkspaceLogDir(context, workspaceID string) (string, error)
	MachinesDir(context string) (string, error)
	MachineDir(context, machineID string) (string, error)
	ProvidersDir(context string) (string, error)
	ProviderDir(context, providerName string) (string, error)
	ProviderBinariesDir(context, providerName string) (string, error)
	ProviderDaemonDir(context, providerName string) (string, error)
	PlatformInstancesDir(context string) (string, error)
	PlatformInstanceDir(context, platformInstanceHost string) (string, error)
	LocksDir(context string) (string, error)

	// GatewayDir is the owner-only directory holding the remote access
	// gateway policy, host key, worker state and control socket.
	GatewayDir() (string, error)

	// Cache sub-paths.
	AgentCacheDir() (string, error)
	ProviderDownloadCacheDir() (string, error)
	FeatureCacheDir(hashedID string) (string, error)
	PlatformCacheDir() (string, error)
	SSHKeysDir() (string, error)

	// Runtime sub-paths.
	DaemonPIDFile() (string, error)
	DaemonLockFile() (string, error)
	DaemonStreamsFile() (string, error)
	ProcessPIDFile(name string) (string, error)
	ProcessLockFile(name string) (string, error)
	ProcessStreamsFile(name string) (string, error)

	// State sub-paths.
	LogDir() (string, error)
	TaskDir() (string, error)
	ActivityDir() (string, error)
	// RunDir holds the sockets of background processes.
	RunDir() (string, error)
	WorkspaceLogsDir() (string, error)
}

// basePathManager implements every sub-path method by delegating the top-level
// directory resolution to the embedded pm field (the concrete per-OS struct).
type basePathManager struct {
	pathManagerSettings
	pm PathManager // self-reference wired after construction
}

type pathManagerSettings struct {
	readOnly     bool
	homeOverride string
}

// --- Config paths ---

func (b *basePathManager) ConfigFilePath() (string, error) {
	if p := os.Getenv(EnvConfig); p != "" {
		return p, nil
	}

	dir, err := b.pm.ConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, ConfigFile), nil
}

// --- Data sub-paths (context-relative) ---

func (b *basePathManager) ContextDir(context string) (string, error) {
	return joinUnder(b.pm.DataDir, "contexts", context)
}

func (b *basePathManager) WorkspacesDir(context string) (string, error) {
	return b.inContext(context, "workspaces")
}

func (b *basePathManager) WorkspaceDir(context, workspaceID string) (string, error) {
	return b.inContext(context, "workspaces", workspaceID)
}

// WorkspaceAgentDir is where host-side `devsy internal agent workspace ...` invocations
// store their per-workspace state. It lives under WorkspaceDir so a single
// os.RemoveAll(WorkspaceDir) wipes it during workspace delete. Container-side
// agent invocations still resolve their home via FindAgentHomeDir and are
// unaffected.
func (b *basePathManager) WorkspaceAgentDir(context, workspaceID string) (string, error) {
	return b.inContext(context, "workspaces", workspaceID, "agent")
}

// WorkspaceContentsDir is the per-context parent of workspace content folders.
// It is never removed on delete, keeping a stable host inode for the bind-mount
// source's parent across up -> delete -> up (avoids Docker Desktop's stale
// file-share inode cache).
func (b *basePathManager) WorkspaceContentsDir(context string) (string, error) {
	return b.inContext(context, "contents")
}

// WorkspaceContentDir is the bind-mount source leaf under WorkspaceContentsDir.
func (b *basePathManager) WorkspaceContentDir(context, workspaceID string) (string, error) {
	return b.inContext(context, "contents", workspaceID)
}

// WorkspaceLogDir is the per-workspace log directory used by the desktop's
// streaming-log store. Lives under WorkspaceDir for the same reason as
// WorkspaceAgentDir.
func (b *basePathManager) WorkspaceLogDir(context, workspaceID string) (string, error) {
	return b.inContext(context, "workspaces", workspaceID, "logs")
}

func (b *basePathManager) MachinesDir(context string) (string, error) {
	return b.inContext(context, "machines")
}

func (b *basePathManager) MachineDir(context, machineID string) (string, error) {
	return b.inContext(context, "machines", machineID)
}

func (b *basePathManager) ProvidersDir(context string) (string, error) {
	return b.inContext(context, "providers")
}

func (b *basePathManager) ProviderDir(context, providerName string) (string, error) {
	return b.inContext(context, "providers", providerName)
}

func (b *basePathManager) ProviderBinariesDir(context, providerName string) (string, error) {
	return b.inContext(context, "providers", providerName, "binaries")
}

func (b *basePathManager) ProviderDaemonDir(context, providerName string) (string, error) {
	return b.inContext(context, "providers", providerName, "daemon")
}

func (b *basePathManager) PlatformInstancesDir(context string) (string, error) {
	return b.inContext(context, "pro_instances")
}

func (b *basePathManager) PlatformInstanceDir(
	context, platformInstanceHost string,
) (string, error) {
	return b.inContext(context, "pro_instances", platformInstanceHost)
}

func (b *basePathManager) LocksDir(context string) (string, error) {
	return b.inContext(context, "locks")
}

// GatewayDir lives under the data directory, never the shared runtime
// directory, so a second local user cannot reach it through a temp path.
func (b *basePathManager) GatewayDir() (string, error) {
	return joinUnder(b.pm.DataDir, "gateway")
}

// --- Cache sub-paths ---

func (b *basePathManager) AgentCacheDir() (string, error) {
	return joinUnder(b.pm.CacheDir, "agents")
}

func (b *basePathManager) ProviderDownloadCacheDir() (string, error) {
	return joinUnder(b.pm.CacheDir, "providers")
}

func (b *basePathManager) FeatureCacheDir(hashedID string) (string, error) {
	return joinUnder(b.pm.CacheDir, "features", hashedID)
}

func (b *basePathManager) PlatformCacheDir() (string, error) {
	return joinUnder(b.pm.CacheDir, "platform")
}

func (b *basePathManager) SSHKeysDir() (string, error) {
	return joinUnder(b.pm.CacheDir, "keys")
}

// --- Runtime sub-paths ---

func (b *basePathManager) DaemonPIDFile() (string, error) {
	return joinUnder(b.pm.RuntimeDir, DaemonProcessName+".pid")
}

func (b *basePathManager) DaemonLockFile() (string, error) {
	return joinUnder(b.pm.RuntimeDir, DaemonProcessName+".lock")
}

func (b *basePathManager) DaemonStreamsFile() (string, error) {
	return joinUnder(b.pm.RuntimeDir, DaemonProcessName+".streams")
}

func (b *basePathManager) ProcessPIDFile(name string) (string, error) {
	return joinUnder(b.pm.RuntimeDir, name+".pid")
}

func (b *basePathManager) ProcessLockFile(name string) (string, error) {
	return joinUnder(b.pm.RuntimeDir, name+".lock")
}

func (b *basePathManager) ProcessStreamsFile(name string) (string, error) {
	return joinUnder(b.pm.RuntimeDir, name+".streams")
}

// --- State sub-paths ---

func (b *basePathManager) LogDir() (string, error) {
	return joinUnder(b.pm.StateDir, "logs")
}

func (b *basePathManager) ActivityDir() (string, error) {
	return joinUnder(b.pm.StateDir, "activity")
}

func (b *basePathManager) RunDir() (string, error) {
	return joinUnder(b.pm.StateDir, "run")
}

// TaskDir holds state files for detached background tasks.
func (b *basePathManager) TaskDir() (string, error) {
	return joinUnder(b.pm.StateDir, "tasks")
}

// WorkspaceLogsDir holds retained build and lifecycle output for workspace
// runs. It sits outside the per-workspace directory so removing a workspace
// does not remove its history.
func (b *basePathManager) WorkspaceLogsDir() (string, error) {
	return joinUnder(b.pm.StateDir, "workspace-logs")
}

func (b *basePathManager) ensureDir(path string) (string, error) {
	if b.readOnly {
		return path, nil
	}

	// #nosec G703 -- paths are derived from user-controlled env vars (XDG_*) or
	// well-known OS defaults; path traversal is not a concern for a CLI tool
	// running as the invoking user.
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", fmt.Errorf("create directory %s: %w", path, err)
	}

	return path, nil
}

// homeOverrideDir prefers the instance home over DEVSY_HOME, falling through
// to the OS-native default when both are empty.
func (b *basePathManager) homeOverrideDir(sub ...string) (string, bool, error) {
	home := b.homeOverride
	if home == "" {
		home = os.Getenv(EnvHome)
	}
	if home == "" {
		return "", false, nil
	}

	dir, err := b.ensureDir(filepath.Join(append([]string{home}, sub...)...))

	return dir, true, err
}

// inContext returns elems joined beneath ContextDir(context).
func (b *basePathManager) inContext(context string, elems ...string) (string, error) {
	return joinUnder(func() (string, error) { return b.ContextDir(context) }, elems...)
}

var (
	defaultPM     PathManager
	defaultPMOnce sync.Once
	defaultPMMu   sync.Mutex
)

// NewPathManager returns a new PathManager for the current platform.
func NewPathManager() PathManager {
	return newPlatformPathManager(pathManagerSettings{})
}

// NewReadOnlyPathManager resolves the same paths as NewPathManager without
// creating directories. Returned paths need not exist or be writable.
func NewReadOnlyPathManager() PathManager {
	return NewReadOnlyPathManagerForHome("")
}

// NewReadOnlyPathManagerForHome resolves paths without creating directories.
// A nonempty home overrides DEVSY_HOME; empty uses the environment/native defaults.
// DEVSY_CONFIG still overrides ConfigFilePath, and SystemBinDir remains native.
// Returned paths need not exist or be writable and do not establish confinement.
func NewReadOnlyPathManagerForHome(home string) PathManager {
	return newPlatformPathManager(pathManagerSettings{readOnly: true, homeOverride: home})
}

// DefaultPathManager returns the process-wide singleton PathManager.
func DefaultPathManager() PathManager {
	defaultPMMu.Lock()
	defer defaultPMMu.Unlock()

	defaultPMOnce.Do(func() {
		defaultPM = NewPathManager()
	})

	return defaultPM
}

// SetPathManager replaces the singleton PathManager (for testing).
func SetPathManager(pm PathManager) {
	defaultPMMu.Lock()
	defer defaultPMMu.Unlock()

	defaultPM = pm
	// Mark the Once as done so future DefaultPathManager() calls return pm.
	defaultPMOnce.Do(func() {})
}

// ResetPathManager clears the singleton so the next DefaultPathManager call
// creates a fresh instance. Intended for tests only.
func ResetPathManager() {
	defaultPMMu.Lock()
	defer defaultPMMu.Unlock()

	defaultPM = nil
	defaultPMOnce = sync.Once{}
}
