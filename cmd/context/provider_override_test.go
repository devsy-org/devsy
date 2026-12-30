package context

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestContextSelectionDoesNotPersistProviderOverride(t *testing.T) {
	for _, action := range []string{"create", "use"} {
		t.Run(action, func(t *testing.T) {
			setupCreateContextTest(t)
			cfg, err := config.LoadConfig("", "")
			require.NoError(t, err)
			cfg.Current().DefaultProvider = "docker"
			if action == "use" {
				cfg.Contexts["staging"] = &config.ContextConfig{}
			}
			require.NoError(t, config.SaveConfig(cfg))
			global := &flags.GlobalFlags{Provider: "ssh"}
			if action == "create" {
				err = (&CreateCmd{GlobalFlags: global}).Run(context.Background(), "staging")
			} else {
				err = (&UseCmd{GlobalFlags: global}).Run(context.Background(), "staging")
			}
			require.NoError(t, err)
			cfg, err = config.LoadConfig("", "")
			require.NoError(t, err)
			require.Equal(t, "staging", cfg.DefaultContext)
			require.Equal(t, "docker", cfg.Contexts[config.DefaultContext].DefaultProvider)
		})
	}
}
