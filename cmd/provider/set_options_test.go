package provider

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
)

func TestSetExplicitOptionsOverrideEnvironment(t *testing.T) {
	tests := []struct {
		name   string
		option string
	}{
		{name: "case insensitive", option: "foo_region=cli-region"},
		{name: "short name", option: "REGION=cli-region"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := setupProviderOperationTest(t)
			manifest := filepath.Join(t.TempDir(), "provider.yaml")
			const contents = `name: foo
exec:
  command: ['true']
options:
  FOO_REGION:
    description: Region
  FOO_ZONE:
    description: Zone
`
			require.NoError(t, os.WriteFile(manifest, []byte(contents), 0o600))
			_, err := workspace.AddProvider(t.Context(), cfg, testProviderFoo, manifest)
			require.NoError(t, err)
			t.Setenv("DEVSY_PROVIDER_FOO_FOO_REGION", "env-region")
			t.Setenv("DEVSY_PROVIDER_FOO_FOO_ZONE", "env-zone")

			cmd := NewSetCmd(&flags.GlobalFlags{})
			cmd.SetArgs([]string{testProviderFoo, "--skip-init", "-o", tt.option})
			require.NoError(t, cmd.ExecuteContext(t.Context()))

			stored, err := config.LoadConfig(cfg.DefaultContext, "")
			require.NoError(t, err)
			options := stored.ProviderOptions(testProviderFoo)
			require.Equal(t, "cli-region", options["FOO_REGION"].Value)
			require.Equal(t, "env-zone", options["FOO_ZONE"].Value)
		})
	}
}
