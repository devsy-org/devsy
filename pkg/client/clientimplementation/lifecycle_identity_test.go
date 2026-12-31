package clientimplementation

import (
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/config"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestLifecycleIdentityRejectsUnboundContainers(t *testing.T) {
	useTempDevsyHome(t, t.TempDir())
	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	workspace := &provider.Workspace{ID: "app", UID: "generation", Context: cfg.DefaultContext}
	require.NoError(t, provider.SaveWorkspaceConfig(workspace))
	local := provider.ProviderAgentConfig{Local: config.BoolTrue}
	client := &workspaceClient{
		devsyConfig:       cfg,
		providerConfig:    &provider.ProviderConfig{Name: "docker", Agent: local},
		providerWorkspace: workspace,
	}
	dir, err := agent.CreateAgentWorkspaceDir("", workspace.Context, workspace.ID)
	require.NoError(t, err)
	saved := &provider.AgentWorkspaceInfo{
		Origin:     dir,
		Agent:      local,
		Workspace:  workspace,
		CLIOptions: provider.CLIOptions{IDLabels: []string{"group=shared"}},
	}
	require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
	_, err = client.agentWorkspaceCommand("stop")
	require.ErrorContains(t, err, "no saved container result")
	tunnel := provider.CLIOptions{ContainerTunnel: true}
	_, _, err = client.AgentInfo(tunnel)
	require.ErrorContains(t, err, "no saved container result")
	require.NoError(t, provider.SaveWorkspaceResult(workspace, &devconfig.Result{
		ContainerDetails: &devconfig.ContainerDetails{ID: "recorded"},
	}))
	checkTunnelIdentity(t, client, dir)
	for _, previous := range []*provider.Workspace{
		{ID: "another-app", UID: workspace.UID, Context: workspace.Context},
		{ID: workspace.ID, UID: "previous-generation", Context: workspace.Context},
		{ID: workspace.ID, UID: workspace.UID, Context: "other-context"},
	} {
		saved.Workspace = previous
		require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
		command, err := client.agentWorkspaceCommand("delete")
		require.ErrorContains(t, err, "saved agent identity does not match")
		require.Empty(t, command)
		_, _, err = client.AgentInfo(tunnel)
		require.ErrorContains(t, err, "saved agent identity does not match")
	}
}

func checkTunnelIdentity(t *testing.T, client *workspaceClient, dir string) {
	t.Helper()
	for range 2 {
		encoded, _, err := client.AgentInfo(provider.CLIOptions{ContainerTunnel: true})
		require.NoError(t, err)
		info, _, err := agent.DecodeWorkspaceInfo(encoded)
		require.NoError(t, err)
		require.Equal(t, "recorded", info.LifecycleContainerID)
		require.Equal(t, []string{"group=shared"}, info.ExecIDLabels)
		require.Empty(t, info.CLIOptions.IDLabels)
		info.Origin = dir
		require.NoError(t, agent.PersistAgentWorkspaceInfo(info))
	}
	_, startup, err := client.AgentInfo(provider.CLIOptions{})
	require.NoError(t, err)
	require.ErrorContains(t, agent.ValidateRestartLabels(startup), "--id-label")
}
