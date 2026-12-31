package clientimplementation

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/config"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestAttachmentNeedsUsableResult(t *testing.T) {
	useTempDevsyHome(t, t.TempDir())
	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	ws := &provider.Workspace{
		ID:      "attached",
		Context: cfg.DefaultContext,
		Source:  provider.WorkspaceSource{Container: "web"},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	local := provider.ProviderAgentConfig{Local: config.BoolTrue}
	client := &workspaceClient{
		devsyConfig:       cfg,
		providerConfig:    &provider.ProviderConfig{Name: "docker", Agent: local},
		providerWorkspace: ws,
	}
	_, first, err := client.AgentInfo(provider.CLIOptions{})
	require.NoError(t, err)
	require.Empty(t, first.LifecycleContainerID)
	_, err = client.agentWorkspaceCommand("stop")
	require.ErrorContains(t, err, "no saved container result")
	dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
	require.NoError(t, err)
	for _, data := range []string{`{`, `{}`, `{"containerDetails":{"Id":""}}`} {
		path := filepath.Join(dir, provider.WorkspaceResultFile)
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
		_, _, err = client.AgentInfo(provider.CLIOptions{})
		require.Error(t, err)
		_, err = client.agentWorkspaceCommand("status")
		require.ErrorIs(t, err, errLifecycleIdentity)
	}
	client.providerConfig.Agent.Local = config.BoolFalse
	_, remote, err := client.AgentInfo(provider.CLIOptions{})
	require.NoError(t, err)
	require.Empty(t, remote.LifecycleContainerID)
}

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
	require.NoError(t, provider.SaveWorkspaceResult(workspace, &devconfig.Result{
		ContainerDetails: &devconfig.ContainerDetails{ID: "recorded"},
	}))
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
	}
}
