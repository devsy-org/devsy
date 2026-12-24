package cmd

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoHostCredentialsTurnsOffEveryForwarding(t *testing.T) {
	for _, set := range []struct {
		name string
		args []string
		env  string
	}{
		{name: "flag", args: []string{"--no-host-credentials", startupContextCommandName, cmdList}},
		{name: "environment", args: []string{startupContextCommandName, cmdList}, env: config.BoolTrue},
	} {
		t.Run(set.name, func(t *testing.T) {
			t.Setenv(config.EnvHome, t.TempDir())
			t.Setenv(config.EnvNoHostCredentials, set.env)
			root, _ := BuildRoot()
			root.SetArgs(set.args)
			require.NoError(t, root.Execute())

			loaded := &config.Config{
				DefaultContext: config.DefaultContext,
				Contexts: map[string]*config.ContextConfig{config.DefaultContext: {
					Options: map[string]config.OptionValue{
						config.ContextOptionSSHInjectGitCredentials: {Value: config.BoolTrue},
					},
				}},
			}
			for _, option := range []string{
				config.ContextOptionSSHInjectGitCredentials,
				config.ContextOptionSSHInjectDockerCredentials,
				config.ContextOptionGitHubCLIForwarding,
				config.ContextOptionSSHAgentForwarding,
			} {
				assert.Equal(t, config.BoolFalse, loaded.ContextOption(option), option)
			}
		})
	}
}
