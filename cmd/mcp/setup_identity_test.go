package mcp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	historyWorkspace = "build-api"
	historyUID       = "current-identity"
	historyProxy     = "history-proxy"
)

func setupHistoryHome(t *testing.T) *workspacelogs.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	store, err := workspacelogs.OpenDefault()
	require.NoError(t, err)
	return store
}

func TestSetupRunsLeavesMissingHomeAbsent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "not-created")
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	g := &flags.GlobalFlags{Context: config.DefaultContext}
	out, err := handleSetupRuns(t.Context(), g, setupRunsInput{})
	require.NoError(t, err)
	require.Empty(t, out.Runs)
	require.NoDirExists(t, home)
	_, err = handleSetupRuns(t.Context(), g, setupRunsInput{Name: historyWorkspace})
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoDirExists(t, home)
}

func TestSetupRunsReadsOnlyTheCurrentLocalIdentity(t *testing.T) {
	store := setupHistoryHome(t)
	ws := &provider.Workspace{
		ID: historyWorkspace, Context: config.DefaultContext, UID: historyUID,
		Provider: provider.WorkspaceProviderConfig{Name: "removed-provider"},
		Machine:  provider.WorkspaceMachineConfig{ID: "removed-machine"},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	for _, spec := range []workspacelogs.RunSpec{
		{Context: ws.Context, WorkspaceUID: ws.UID, WorkspaceIDAtStart: "before-rename"},
		{Context: ws.Context, WorkspaceUID: "old-identity", WorkspaceIDAtStart: ws.ID},
		{Context: "other", WorkspaceUID: ws.UID, WorkspaceIDAtStart: ws.ID},
	} {
		spec.Command = "up"
		_, err := store.CreateRun(spec)
		require.NoError(t, err)
	}
	g := &flags.GlobalFlags{Context: ws.Context, Owner: platform.SelfOwnerFilter}
	out, err := handleSetupRuns(t.Context(), g, setupRunsInput{Name: ws.ID})
	require.NoError(t, err)
	require.Len(t, out.Runs, 1)
	require.Equal(t, "before-rename", out.Runs[0].WorkspaceAtStart)
	ws.UID = ""
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	_, err = handleSetupRuns(t.Context(), g, setupRunsInput{Name: ws.ID})
	require.ErrorContains(t, err, "no identity")
}

func TestSetupRunsDoesNotReconcilePlatformWorkspaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	setupHistoryHome(t)
	marker := filepath.Join(t.TempDir(), "queried")
	cfg, err := config.LoadConfig(config.DefaultContext, "")
	require.NoError(t, err)
	cfg.Current().Providers[historyProxy] = &config.ProviderConfig{Initialized: true}
	require.NoError(t, config.SaveConfig(cfg))
	proxy := &provider.ProviderConfig{Name: historyProxy}
	unexpected := []string{"sh", "-c", "exit 1"}
	proxy.Exec.Proxy = &provider.ProxyCommands{
		Status: unexpected, Stop: unexpected, Delete: unexpected, Ssh: unexpected, Up: unexpected,
		List: provider.ListProxyCommands{Workspaces: []string{
			"sh", "-c", `touch "$1"; echo '[]'`, "list", marker,
		}},
	}
	require.NoError(t, provider.SaveProviderConfig(cfg.DefaultContext, proxy))
	ssh := filepath.Join(t.TempDir(), "ssh-config")
	const savedHost = "Host other-platform.devsy\n  HostName fixture\n"
	require.NoError(t, os.WriteFile(ssh, []byte(savedHost), 0o600))
	other := &provider.Workspace{
		ID: "other-platform", UID: "other-identity", Context: cfg.DefaultContext,
		Provider:      provider.WorkspaceProviderConfig{Name: historyProxy},
		Platform:      &provider.PlatformMetadata{InstanceName: "retained"},
		SSHConfigPath: ssh, SSHConfigIncludePath: ssh,
	}
	require.NoError(t, provider.SaveWorkspaceConfig(other))
	require.NoError(t, provider.SaveWorkspaceConfig(&provider.Workspace{
		ID: historyWorkspace, UID: historyUID, Context: cfg.DefaultContext,
	}))
	g := &flags.GlobalFlags{Context: cfg.DefaultContext}
	_, lookupErr := handleSetupRuns(t.Context(), g, setupRunsInput{Name: historyWorkspace})
	remaining, err := provider.LoadWorkspaceConfig(cfg.DefaultContext, other.ID)
	require.NoError(t, err)
	require.Equal(t, other.UID, remaining.UID)
	contents, err := os.ReadFile(filepath.Clean(ssh))
	require.NoError(t, err)
	require.Equal(t, savedHost, string(contents))
	require.NoError(t, lookupErr)
	g.Owner = platform.SelfOwnerFilter
	_, err = handleSetupRuns(t.Context(), g, setupRunsInput{Name: other.ID})
	require.ErrorContains(t, err, "owner")
	require.NoFileExists(t, marker)
}
