package cmd

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoHostCredentialsTurnsOffForwardingOptions(t *testing.T) {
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

func TestNoHostCredentialsOverridesForwardingFlags(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvNoHostCredentials, "")
	root, _ := BuildRoot()
	ssh, _, err := root.Find(strings.Fields("workspace ssh"))
	require.NoError(t, err)
	require.NoError(t, ssh.Flags().Set(names.SSHGPGForwarding, config.BoolTrue))
	require.NoError(t, ssh.Flags().Set(names.GitSSHSigningKey, "key.pub"))

	require.NoError(t, dropCredentialFlags(ssh))

	assert.Equal(t, config.BoolFalse, ssh.Flags().Lookup(names.SSHGPGForwarding).Value.String())
	assert.Empty(t, ssh.Flags().Lookup(names.GitSSHSigningKey).Value.String())
}
