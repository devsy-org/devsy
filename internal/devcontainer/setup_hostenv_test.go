package devcontainer

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/compress"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupPayloadCarriesNoUnrequestedHostVariables(t *testing.T) {
	const marker = "host-only-marker"
	t.Setenv("DEVSY_TEST_HOST_ONLY", marker)

	r := &runner{
		workspaceConfig: &provider.AgentWorkspaceInfo{
			Workspace: &provider.Workspace{ID: "ws"},
		},
		localWorkspaceFolder: t.TempDir(),
	}
	raw := &config.DevContainerConfig{}
	substitution := r.buildSubstitutionContext(provider.CLIOptions{}, raw)
	require.True(t, substitution.Env["DEVSY_TEST_HOST_ONLY"] == marker)

	info, err := r.prepareSetupInfo(&setupContainerParams{
		rawConfig:           raw,
		mergedConfig:        &config.MergedDevContainerConfig{},
		substitutionContext: substitution,
		containerDetails:    &config.ContainerDetails{},
	})
	require.NoError(t, err)

	for _, payload := range []string{info.compressed, info.workspaceConfigCompressed} {
		decompressed, err := compress.Decompress(payload)
		require.NoError(t, err)
		assert.False(
			t,
			strings.Contains(decompressed, marker),
			"host variable reached the container",
		)
	}
}
