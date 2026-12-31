package agentworkspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/compress"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplacementRetainsWorkspaceWhenRunnerUnavailable(t *testing.T) {
	for _, operation := range []string{"up", "build"} {
		t.Run(operation, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv(config.EnvHome, home)
			info := provider.AgentWorkspaceInfo{
				Workspace: &provider.Workspace{
					Context: config.DefaultContext,
					ID:      "reuse",
					UID:     "old",
				},
				Agent: provider.ProviderAgentConfig{
					DataPath: home,
					Docker: provider.ProviderDockerDriverConfig{
						Path: filepath.Join(home, "missing-docker"),
					},
				},
			}
			origin, err := agent.CreateAgentWorkspaceDir(
				home,
				config.DefaultContext,
				info.Workspace.ID,
			)
			require.NoError(t, err)
			info.Origin = origin
			require.NoError(t, agent.PersistAgentWorkspaceInfo(&info))
			override := filepath.Join(origin, "compose.override.yaml")
			require.NoError(t, os.WriteFile(override, []byte("services: {}"), 0o600))

			info.Workspace.UID = "new"
			info.Agent.Local = config.BoolTrue
			data, err := json.Marshal(info)
			require.NoError(t, err)
			encoded, err := compress.Compress(string(data))
			require.NoError(t, err)
			if operation == "up" {
				err = (&UpCmd{WorkspaceInfo: encoded}).Run(t.Context())
			} else {
				err = (&BuildCmd{WorkspaceInfo: encoded}).Run(t.Context())
			}
			require.ErrorIs(t, err, devcontainer.ErrTeardownPreflight)
			saved, err := agent.ParseAgentWorkspaceInfo(
				filepath.Join(origin, provider.WorkspaceConfigFile),
			)
			require.NoError(t, err)
			assert.Equal(t, "old", saved.Workspace.UID)
			assert.FileExists(t, override)
		})
	}
}

func TestDeleteRetainsRecoveryFilesWhenRunnerUnavailable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.EnvHome, home)
	content := filepath.Join(home, "cached-content")
	missingRuntime := filepath.Join(home, "missing-docker")
	info := provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{Context: config.DefaultContext, ID: "recovery"},
		Agent: provider.ProviderAgentConfig{
			DataPath: filepath.Join(home, "agent"),
			Local:    config.BoolTrue,
			Docker:   provider.ProviderDockerDriverConfig{Path: missingRuntime, Runtime: "docker"},
		},
		ContentFolder: content,
	}
	origin, err := agent.CreateAgentWorkspaceDir(
		info.Agent.DataPath,
		info.Workspace.Context,
		info.Workspace.ID,
	)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(content, 0o700))
	agentFile := filepath.Join(origin, "recovery.txt")
	contentFile := filepath.Join(content, "work.txt")
	require.NoError(t, os.WriteFile(agentFile, []byte("agent recovery"), 0o600))
	require.NoError(t, os.WriteFile(contentFile, []byte("unsaved work"), 0o600))
	data, err := json.Marshal(info)
	require.NoError(t, err)
	encoded, err := compress.Compress(string(data))
	require.NoError(t, err)

	cmd := &DeleteCmd{Container: true, WorkspaceInfo: encoded}
	err = cmd.Run(t.Context())
	require.ErrorIs(t, err, devcontainer.ErrTeardownPreflight)
	require.ErrorContains(t, err, missingRuntime)
	assert.DirExists(t, origin)
	assert.DirExists(t, content)
	gotAgent, err := os.ReadFile(filepath.Clean(agentFile))
	require.NoError(t, err)
	assert.Equal(t, "agent recovery", string(gotAgent))
	gotContent, err := os.ReadFile(filepath.Clean(contentFile))
	require.NoError(t, err)
	assert.Equal(t, "unsaved work", string(gotContent))
}
