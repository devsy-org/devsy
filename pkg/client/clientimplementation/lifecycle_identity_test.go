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

func attachmentClient(t *testing.T) *workspaceClient {
	t.Helper()
	useTempDevsyHome(t, t.TempDir())
	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	ws := &provider.Workspace{
		ID:      "attached",
		UID:     "current",
		Context: cfg.DefaultContext,
		Source:  provider.WorkspaceSource{Container: "web"},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	local := provider.ProviderAgentConfig{Local: config.BoolTrue}
	return &workspaceClient{
		devsyConfig:       cfg,
		providerConfig:    &provider.ProviderConfig{Name: "docker", Agent: local},
		providerWorkspace: ws,
	}
}

func TestAttachmentNeedsUsableResult(t *testing.T) {
	client := attachmentClient(t)
	ws := client.providerWorkspace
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

func TestAttachmentWithoutResult(t *testing.T) {
	client := attachmentClient(t)
	ws := client.providerWorkspace
	dir, err := agent.CreateAgentWorkspaceDir("", ws.Context, ws.ID)
	require.NoError(t, err)
	saved := &provider.AgentWorkspaceInfo{
		Origin:    dir,
		Workspace: ws,
		Agent:     client.providerConfig.Agent,
	}
	checkAttachmentRequests(t, client, "")
	require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
	checkAttachmentRequests(t, client, "")
	saved.LastDevContainerConfig = &devconfig.DevContainerConfigWithPath{}
	require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
	checkAttachmentRequests(t, client, "devsy workspace delete attached --context default --force")
	checkAttachmentResume(t, client, saved)
	ws.UID = "replacement"
	checkAttachmentRequests(t, client, "")
	path := filepath.Join(dir, provider.WorkspaceConfigFile)
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	checkAttachmentRequests(t, client, "read attachment record")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	checkAttachmentRequests(t, client, "read attachment record")
	client.providerConfig.Agent.Local = config.BoolFalse
	_, info, err := client.AgentInfo(provider.CLIOptions{})
	require.NoError(t, err)
	require.Empty(t, info.LifecycleContainerID)
	_, err = client.agentWorkspaceCommand("stop")
	require.NoError(t, err)
}

func checkAttachmentResume(
	t *testing.T,
	client *workspaceClient,
	saved *provider.AgentWorkspaceInfo,
) {
	t.Helper()
	saved.AttachedContainerID = "recorded"
	require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
	_, info, err := client.AgentInfo(provider.CLIOptions{})
	require.NoError(t, err)
	require.Equal(t, "recorded", info.LifecycleContainerID)
	require.Equal(t, "recorded", info.AttachedContainerID)
	for _, operation := range []string{"stop", "status"} {
		_, err = client.agentWorkspaceCommand(operation)
		require.ErrorContains(t, err, "no saved container result")
	}
	saved.AttachedContainerID = ""
	require.NoError(t, agent.PersistAgentWorkspaceInfo(saved))
}

func checkAttachmentRequests(t *testing.T, client *workspaceClient, wantErr string) {
	t.Helper()
	encoded, info, err := client.AgentInfo(provider.CLIOptions{})
	if wantErr == "" {
		require.NoError(t, err)
		require.Empty(t, info.LifecycleContainerID)
		wantErr = "no saved container result"
	} else {
		require.ErrorContains(t, err, wantErr)
		require.Empty(t, encoded)
	}
	for _, operation := range []string{"stop", "delete"} {
		command, err := client.agentWorkspaceCommand(operation)
		require.ErrorContains(t, err, wantErr)
		require.Empty(t, command)
	}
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
