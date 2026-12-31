package up

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
)

func TestFirstStartCannotClaimWorkspaceDuringRename(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses Linux flock")
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("requires flock")
	}
	setupUpTestHome(t)
	t.Setenv(config.EnvHome, t.TempDir())
	cfg := testConfig()
	ws := &provider.Workspace{
		ID:       "before-rename",
		UID:      "original-uid",
		Context:  cfg.DefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: "rename-fixture"},
	}
	pc := &provider.ProviderConfig{Name: ws.Provider.Name}
	pc.Agent.Local = config.BoolTrue
	pc.Exec.Command = []string{"sh", "-c", "echo NotFound"}
	blocked := filepath.Join(t.TempDir(), "blocked")
	t.Setenv("RENAME_PROBE_BLOCKED", blocked)
	pc.Agent.Docker.Path = renameLockProbe(t, ws)
	require.NoError(t, provider.SaveProviderConfig(ws.Context, pc))
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	waiting, err := workspace.OpenLocal(cfg, ws.ID)
	require.NoError(t, err)

	opts := workspace.RenameOptions{DevsyConfig: cfg, OldName: ws.ID, NewName: "renamed"}
	require.NoError(t, workspace.Rename(t.Context(), opts))
	require.FileExists(t, blocked, "first startup must not acquire the lock during cleanup")
	require.True(t, provider.WorkspaceExists(ws.Context, opts.NewName))
	require.NoError(t, waiting.Lock(t.Context()))
	defer waiting.Unlock()
	require.ErrorIs(t, checkWorkspaceBeforeUp(waiting.WorkspaceConfig()), os.ErrNotExist)
}

func renameLockProbe(t *testing.T, ws *provider.Workspace) string {
	t.Helper()
	lock, err := clientimplementation.WorkspaceLockPath(ws.Context, ws.ID)
	require.NoError(t, err)
	dir := t.TempDir()
	t.Setenv("RENAME_PROBE_LOCK", lock)
	binary := filepath.Join(dir, "docker")
	script := `#!/bin/sh
[ "$1" = ps ] || exit 1
flock -n -E 73 "$RENAME_PROBE_LOCK" true
if [ "$?" -eq 73 ]; then touch "$RENAME_PROBE_BLOCKED"; fi
`
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o600))
	// #nosec G302 -- The test Docker executable lives in a private temporary directory.
	require.NoError(t, os.Chmod(binary, 0o700))
	return binary
}
