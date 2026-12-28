package context

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestSetUsesContextFlag(t *testing.T) {
	const targetContext = "staging"
	setupCreateContextTest(t)
	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	cfg.Contexts[targetContext] = &config.ContextConfig{}
	require.NoError(t, config.SaveConfig(cfg))

	cmd := &SetOptionsCmd{
		GlobalFlags: &flags.GlobalFlags{Context: targetContext},
		Options:     []string{"LOG_LEVEL=debug"},
	}
	require.NoError(t, cmd.Run(context.Background(), ""))
	cfg, err = config.LoadConfig("", "")
	require.NoError(t, err)
	require.Equal(
		t, "debug", cfg.Contexts[targetContext].Options[config.ContextOptionLogLevel].Value,
	)
	require.NotContains(
		t, cfg.Contexts[config.DefaultContext].Options, config.ContextOptionLogLevel,
	)
}
