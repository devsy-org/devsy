package options

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

func TestResolveAgentConfigCredentialForwarding(t *testing.T) {
	const on, off = config.BoolTrue, config.BoolFalse
	cases := []struct {
		name     string
		provider string
		context  string
		want     types.StrBool
	}{
		{name: "both unset", want: on},
		{name: "provider off", provider: off, want: off},
		{name: "provider off beats context on", provider: off, context: on, want: off},
		{name: "context off", context: off, want: off},
		{name: "context off beats provider on", provider: on, context: off, want: off},
		{name: "provider on", provider: on, want: on},
		{name: "provider off in capitals", provider: "False", want: off},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := map[string]config.OptionValue{}
			if tc.provider != "" {
				options["INJECT_GIT_CREDENTIALS"] = config.OptionValue{Value: tc.provider}
				options["INJECT_DOCKER_CREDENTIALS"] = config.OptionValue{Value: tc.provider}
			}
			contextOptions := map[string]config.OptionValue{}
			if tc.context != "" {
				contextOptions[config.ContextOptionSSHInjectGitCredentials] = config.OptionValue{
					Value: tc.context,
				}
				contextOptions[config.ContextOptionSSHInjectDockerCredentials] = config.OptionValue{
					Value: tc.context,
				}
			}
			devConfig := &config.Config{
				DefaultContext: "default",
				Contexts: map[string]*config.ContextConfig{
					"default": {
						Options:   contextOptions,
						Providers: map[string]*config.ProviderConfig{"test": {Options: options}},
					},
				},
			}
			providerConfig := &provider.ProviderConfig{
				Name: "test",
				Agent: provider.ProviderAgentConfig{ //nolint:gosec // G101: option reference
					InjectGitCredentials:    "${INJECT_GIT_CREDENTIALS}",
					InjectDockerCredentials: "${INJECT_DOCKER_CREDENTIALS}",
				},
			}

			got := ResolveAgentConfig(devConfig, providerConfig, nil, nil)

			assert.Equal(t, tc.want, got.InjectGitCredentials)
			assert.Equal(t, tc.want, got.InjectDockerCredentials)
		})
	}
}
