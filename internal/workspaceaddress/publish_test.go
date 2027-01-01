package workspaceaddress

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
)

func TestAnUnusedPortIsOnlyRejectedWhileAddressesAreOn(t *testing.T) {
	for enabled, rejected := range map[string]bool{config.BoolFalse: false, "true": true} {
		devsyConfig := &config.Config{
			DefaultContext: config.DefaultContext,
			Contexts: map[string]*config.ContextConfig{config.DefaultContext: {
				Options: map[string]config.OptionValue{
					config.ContextOptionWorkspaceAddresses:   {Value: enabled},
					config.ContextOptionWorkspaceAddressPort: {Value: "invalid"},
				},
			}},
		}
		_, err := LoadSettings(devsyConfig)
		assert.Equal(t, rejected, err != nil, enabled)
	}
}
