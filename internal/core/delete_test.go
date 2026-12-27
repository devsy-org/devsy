package core

import (
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func failingDeleteWorkspace(t *testing.T) *config.Config {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell provider command")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DEVSY_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)

	require.NoError(t, provider.SaveProviderConfig(config.DefaultContext, &provider.ProviderConfig{
		Name: "broken",
		Exec: provider.ProviderCommands{
			Command: []string{"exit 1"},
			Delete:  []string{"exit 1"},
		},
	}))
	require.NoError(t, provider.SaveWorkspaceConfig(&provider.Workspace{
		ID:       "stuck",
		UID:      "stuck-uid",
		Context:  config.DefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: "broken"},
	}))
	devsyConfig, err := config.LoadConfig("", "")
	require.NoError(t, err)
	return devsyConfig
}

func TestDeleteForceRemovesAWorkspaceTheProviderCannotDelete(t *testing.T) {
	devsyConfig := failingDeleteWorkspace(t)
	request := DeleteRequest{
		Config:   devsyConfig,
		Name:     "stuck",
		Reporter: status.NewLogReporter(),
	}

	require.Error(t, Delete(t.Context(), request))
	require.True(t, provider.WorkspaceExists(config.DefaultContext, "stuck"))

	request.Force = true
	require.NoError(t, Delete(t.Context(), request))
	require.False(t, provider.WorkspaceExists(config.DefaultContext, "stuck"))

	dir, err := workspacejournal.DefaultDir()
	require.NoError(t, err)
	event, err := workspacejournal.Last(dir, "stuck")
	require.NoError(t, err)
	require.NotNil(t, event)
	require.Equal(t, status.PhaseDeletingWorkspace, event.Phase)
}
