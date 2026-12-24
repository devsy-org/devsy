package clientimplementation

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

func TestAgentInfoCarriesSSHAgentForwardingSetting(t *testing.T) {
	const contextName = "default"
	const name = "forwarding"
	for value, disabled := range map[string]bool{
		config.BoolFalse: true,
		config.BoolTrue:  false,
		"":               false,
	} {
		current := &config.ContextConfig{Options: map[string]config.OptionValue{}}
		if value != "" {
			current.Options[config.ContextOptionSSHAgentForwarding] = config.OptionValue{
				Value: value, UserProvided: true,
			}
		}
		s := &workspaceClient{
			devsyConfig: &config.Config{
				DefaultContext: contextName,
				Contexts:       map[string]*config.ContextConfig{contextName: current},
			},
			providerConfig:    &provider.ProviderConfig{Name: name},
			providerWorkspace: &provider.Workspace{ID: name, Context: contextName},
		}

		info := s.agentInfo(provider.CLIOptions{DisableSSHAgentForwarding: !disabled})

		assert.Equal(t, disabled, info.CLIOptions.DisableSSHAgentForwarding, value)
	}
}
