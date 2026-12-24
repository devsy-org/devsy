package clientimplementation

import (
	"fmt"

	"github.com/devsy-org/devsy/pkg/provider"
)

func parseProviderOptions(
	providerConfig *provider.ProviderConfig,
	userOptionsRaw []string,
) (map[string]string, error) {
	userOptions, err := provider.ParseOptions(userOptionsRaw)
	if err != nil {
		return nil, fmt.Errorf("parse options: %w", err)
	}
	return provider.ResolveOptionNames(providerConfig, userOptions)
}
