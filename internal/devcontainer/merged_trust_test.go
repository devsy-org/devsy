package devcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestCheckMergedTrustByDriver(t *testing.T) {
	privileged := true
	merged := &config.MergedDevContainerConfig{}
	merged.Privileged = &privileged
	params := &resolveParams{
		options:             UpOptions{},
		substitutionContext: &config.SubstitutionContext{},
	}
	params.options.HostTrust = trust.Ask
	kubernetes := &runner{workspaceConfig: &provider.AgentWorkspaceInfo{}}
	kubernetes.workspaceConfig.Agent.Driver = provider.KubernetesDriver
	docker := &runner{workspaceConfig: &provider.AgentWorkspaceInfo{}}

	require.NoError(t, kubernetes.checkMergedTrust(params, merged))
	require.Error(t, docker.checkMergedTrust(params, merged))
}
