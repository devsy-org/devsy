package options

import (
	"os"
	"strings"

	"github.com/devsy-org/devsy/internal/options/resolver"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func resolveAgentCredentials(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
	devConfig *config.Config,
) {
	agentConfig.InjectGitCredentials = resolveCredentialForwarding(
		resolver.ResolveDefaultValue(string(agentConfig.InjectGitCredentials), options),
		devConfig.ContextOption(config.ContextOptionSSHInjectGitCredentials),
	)
	agentConfig.InjectDockerCredentials = resolveCredentialForwarding(
		resolver.ResolveDefaultValue(string(agentConfig.InjectDockerCredentials), options),
		devConfig.ContextOption(config.ContextOptionSSHInjectDockerCredentials),
	)
}

func resolveCredentialForwarding(providerValue, contextValue string) types.StrBool {
	if strings.EqualFold(providerValue, config.BoolFalse) {
		return config.BoolFalse
	}
	return types.StrBool(contextValue)
}

// resolveAgentDownloadURL resolves the agent download URL (env -> context -> default).
func resolveAgentDownloadURL(devConfig *config.Config) string {
	devsyAgentURL := os.Getenv(config.EnvAgentURL)
	if devsyAgentURL != "" {
		return strings.TrimRight(devsyAgentURL, "/") + "/"
	}

	contextAgentOption, ok := devConfig.Current().Options[config.ContextOptionAgentURL]
	if ok && contextAgentOption.Value != "" {
		return strings.TrimRight(contextAgentOption.Value, "/") + "/"
	}

	return config.DefaultAgentDownloadURL()
}

// resolvedOptionScope holds the option sources that decide which resolved
// options are removed.
type resolvedOptionScope struct {
	beforeConfigOptions map[string]config.OptionValue
	providerValues      map[string]config.OptionValue
	providerOptions     map[string]*types.Option
	userOptions         map[string]string
}
