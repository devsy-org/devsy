package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/isolation"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func isolationConfig() *config.Config {
	return &config.Config{
		DefaultContext: presentationContext,
		Contexts:       map[string]*config.ContextConfig{presentationContext: {}},
	}
}

func stubHost(t *testing.T, host isolation.Host) {
	t.Helper()
	previous := checkIsolationHost
	checkIsolationHost = func() isolation.Host { return host }
	t.Cleanup(func() { checkIsolationHost = previous })
}

func microVMProvider() *providerpkg.ProviderConfig {
	return &providerpkg.ProviderConfig{
		Name:  "msb",
		Agent: providerpkg.ProviderAgentConfig{Driver: providerpkg.MicrosandboxDriver},
	}
}

func TestRequireMicroVM(t *testing.T) {
	stubHost(t, isolation.Host{Ready: true})
	devsyConfig := isolationConfig()
	require.NoError(t, requireMicroVM(devsyConfig, microVMProvider()))

	err := requireMicroVM(devsyConfig, &providerpkg.ProviderConfig{Name: DefaultDockerCommand})
	require.ErrorContains(t, err, "does not run workspaces in a microVM")

	stubHost(t, isolation.Host{Reason: "no kvm"})
	err = requireMicroVM(devsyConfig, microVMProvider())
	require.ErrorContains(t, err, "no kvm")
}

func TestKeepIsolationRefusesAContainerWorkspace(t *testing.T) {
	devsyConfig := isolationConfig()
	resolved := resolvedWorkspace{provider: &providerpkg.ProviderConfig{Name: DefaultDockerCommand}}

	require.NoError(t, keepIsolation(devsyConfig, resolved, &providerpkg.Workspace{ID: "a"}, ""))

	err := keepIsolation(devsyConfig, resolved, &providerpkg.Workspace{ID: "a"}, isolation.Strong)
	require.ErrorContains(t, err, "workspace a")

	saved := &providerpkg.Workspace{ID: "a", Isolation: isolation.Strong}
	assert.Error(t, keepIsolation(devsyConfig, resolved, saved, ""))
}
