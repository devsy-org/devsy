package agent

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestRestartLabels(t *testing.T) {
	home := t.TempDir()
	ws := &provider.Workspace{ID: "app", UID: "generation", Context: config.DefaultContext}
	dir, err := CreateAgentWorkspaceDir(home, ws.Context, ws.ID)
	require.NoError(t, err)
	info := &provider.AgentWorkspaceInfo{
		Origin:    dir,
		Workspace: ws,
		Agent:     provider.ProviderAgentConfig{DataPath: home, Local: config.BoolTrue},
	}
	require.NoError(t, ValidateRestartLabels(info))
	require.NoError(t, PersistAgentWorkspaceInfo(info))
	const group = "group=one=two"
	const empty = "empty="
	info.CLIOptions.IDLabels = []string{group, empty}
	info.LifecycleContainerID = "default-container"
	require.ErrorContains(t, ValidateRestartLabels(info), "--id-label")
	info.LifecycleContainerID = ""
	require.NoError(t, ValidateRestartLabels(info))
	require.NoError(t, PersistAgentWorkspaceInfo(info))
	require.NoError(t, ValidateRestartLabels(info))
	info.CLIOptions.IDLabels = []string{empty, group}
	require.NoError(t, ValidateRestartLabels(info))
	for _, labels := range [][]string{nil, {group}, {group, group}, {empty, "group=other"}, {group, empty, "extra=1"}} {
		info.CLIOptions.IDLabels = labels
		err := ValidateRestartLabels(info)
		require.ErrorContains(t, err, "--id-label")
		require.NotContains(t, err.Error(), "one=two")
		require.NotContains(t, err.Error(), "other")
	}
	info.CLIOptions.IDLabels = nil
	for _, change := range []func(*provider.AgentWorkspaceInfo){
		func(i *provider.AgentWorkspaceInfo) { i.Workspace.UID = "replacement" },
		func(i *provider.AgentWorkspaceInfo) { i.Workspace.Source.Container = "imported" },
		func(i *provider.AgentWorkspaceInfo) { i.Agent.Local = config.BoolFalse },
		func(i *provider.AgentWorkspaceInfo) { i.Agent.Driver = provider.KubernetesDriver },
	} {
		request := provider.CloneAgentWorkspaceInfo(info)
		change(request)
		require.NoError(t, ValidateRestartLabels(request))
	}
}
