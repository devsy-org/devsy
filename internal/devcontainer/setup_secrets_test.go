package devcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	testTerminalSecretName = "API_KEY"
)

// Secret values must never ride in the compressed CLIOptions embedded in the
// setup command's arguments; the container pulls them over the tunnel instead.
func TestCompressWorkspaceConfig_StripsSecretValues(t *testing.T) {
	r := &runner{
		workspaceConfig: &provider.AgentWorkspaceInfo{
			Workspace: &provider.Workspace{},
			CLIOptions: provider.CLIOptions{
				SecretsEnv:             []string{"API_KEY=super-secret"},
				TerminalSecretEnvNames: []string{testTerminalSecretName},
				SecretsMount:           []string{"tls.key=key-material"},
				BuildSecrets:           []string{"NPM_TOKEN=npm-secret"},
				GitToken:               &provider.GitToken{Host: "github.com", Token: "ghp_secret"},
				Secrets:                []string{"API_KEY"},
				EnvVars:                []string{"LOG_LEVEL"},
				BuildSecretNames:       []string{"NPM_TOKEN"},
				GitTokenSecret:         "GH_TOKEN",
				GitTokenUsername:       "x-access-token",
			},
		},
	}

	compressed, err := r.compressWorkspaceConfig(&config.MergedDevContainerConfig{}, false, false)
	require.NoError(t, err)
	info, raw, err := agent.DecodeContainerWorkspaceInfo(compressed)
	require.NoError(t, err)

	require.Equal(t, []string{testTerminalSecretName}, info.CLIOptions.TerminalSecretEnvNames)
	for _, value := range []string{
		"super-secret", "key-material", "npm-secret", "ghp_secret",
		"LOG_LEVEL", "NPM_TOKEN", "GH_TOKEN", "x-access-token",
	} {
		require.NotContains(t, raw, value)
	}
}

func TestCompressWorkspaceConfigKeepsHostEnvironmentLocal(t *testing.T) {
	const value = "host-only-value"
	r := &runner{
		workspaceConfig: &provider.AgentWorkspaceInfo{
			Workspace:  &provider.Workspace{},
			CLIOptions: provider.CLIOptions{InitEnv: []string{"TOKEN=" + value}},
			Agent: provider.ProviderAgentConfig{
				Docker: provider.ProviderDockerDriverConfig{
					Env: map[string]string{"DOCKER_HOST": value},
				},
				Apple: provider.ProviderAppleDriverConfig{
					Env: map[string]string{"TOKEN": value},
				},
			},
		},
	}
	compressed, err := r.compressWorkspaceConfig(&config.MergedDevContainerConfig{}, false, false)
	require.NoError(t, err)
	_, raw, err := agent.DecodeContainerWorkspaceInfo(compressed)
	require.NoError(t, err)
	require.NotContains(t, raw, value)
	require.Len(t, r.workspaceConfig.CLIOptions.InitEnv, 1)
	require.Equal(t, value, r.workspaceConfig.Agent.Docker.Env["DOCKER_HOST"])
	require.Equal(t, value, r.workspaceConfig.Agent.Apple.Env["TOKEN"])
}
