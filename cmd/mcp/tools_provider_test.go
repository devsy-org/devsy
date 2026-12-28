package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestProviderAddWithoutUsePreservesDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	initial := &config.Config{
		DefaultContext: "default",
		Contexts: map[string]*config.ContextConfig{
			"default": {
				DefaultProvider: "existing",
				Providers:       map[string]*config.ProviderConfig{},
			},
		},
	}
	require.NoError(t, config.SaveConfig(initial))
	source := filepath.Join(t.TempDir(), "provider.yaml")
	require.NoError(
		t,
		os.WriteFile(source, []byte("name: added\nexec:\n  command: ['true']\n"), 0o600),
	)

	require.NoError(t, runProviderAdd(context.Background(), &flags.GlobalFlags{}, providerAddInput{
		Source: source,
		Use:    false,
	}))
	stored, err := config.LoadConfig("default", "")
	require.NoError(t, err)
	require.Equal(t, "existing", stored.Current().DefaultProvider)
	require.NotNil(t, stored.Current().Providers["added"])
}
