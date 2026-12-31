package agentworkspace

import (
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/compress"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestDeletePreservesCustomIdentityForRetry(t *testing.T) {
	home := t.TempDir()
	ws := &provider.Workspace{ID: "retry", Context: config.DefaultContext, UID: "generation"}
	dir, err := agent.CreateAgentWorkspaceDir(home, ws.Context, ws.ID)
	require.NoError(t, err)
	info := &provider.AgentWorkspaceInfo{
		Origin:    dir,
		Workspace: ws,
		Agent: provider.ProviderAgentConfig{
			Local:    config.BoolTrue,
			DataPath: home,
			Docker:   provider.ProviderDockerDriverConfig{Runtime: "invalid-runtime"},
		},
		ExecIDLabels: []string{"group=shared"},
	}
	require.NoError(t, agent.PersistAgentWorkspaceInfo(info))
	info.LifecycleContainerID = "saved-container"
	data, err := json.Marshal(info)
	require.NoError(t, err)
	payload, err := compress.Compress(string(data))
	require.NoError(t, err)
	cmd := DeleteCmd{WorkspaceInfo: payload, Container: true}
	require.ErrorContains(t, cmd.Run(t.Context()), "invalid runtime")
	labels, err := agent.ReadWorkspaceIDLabels(ws, home)
	require.NoError(t, err)
	require.Equal(t, info.ExecIDLabels, labels)
}
