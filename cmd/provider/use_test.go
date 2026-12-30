package provider

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestUsePersistsDefaultWithProviderOverride(t *testing.T) {
	cfg := setupProviderOperationTest(t)
	cfg.Current().DefaultProvider = testProviderFoo
	require.NoError(t, config.SaveConfig(cfg))
	for _, name := range []string{testProviderFoo, testProviderBar} {
		require.NoError(t, provider.SaveProviderConfig(cfg.DefaultContext, &provider.ProviderConfig{
			Name: name,
			Exec: provider.ProviderCommands{Command: []string{"echo"}},
		}))
	}

	cmd := NewUseCmd(&flags.GlobalFlags{Provider: testProviderFoo})
	cmd.SetArgs([]string{testProviderBar})
	require.NoError(t, cmd.ExecuteContext(t.Context()))

	stored, err := config.LoadConfig(cfg.DefaultContext, "")
	require.NoError(t, err)
	require.Equal(t, testProviderBar, stored.Current().DefaultProvider)
}

func TestNewUseCmd_Wiring(t *testing.T) {
	cmd := NewUseCmd(&flags.GlobalFlags{})
	if cmd.Use != "use <name>" {
		t.Errorf("Use: got %q want %q", cmd.Use, "use <name>")
	}
	if cmd.Short == "" {
		t.Error("Short must be set")
	}
	// ExactArgs(1): passing 0 args must fail, passing 1 must accept (no Run here so just check Args fn).
	if err := cmd.Args(cmd, []string{}); err == nil {
		t.Error("expected error for 0 args")
	}
	if err := cmd.Args(cmd, []string{testProviderFoo}); err != nil {
		t.Errorf("expected no error for 1 arg, got %v", err)
	}
	if err := cmd.Args(cmd, []string{testProviderFoo, testProviderBar}); err == nil {
		t.Error("expected error for 2 args")
	}
}
