package telemetry

import (
	"slices"

	"github.com/devsy-org/devsy/internal/providercatalog"
	"github.com/devsy-org/devsy/providers"
)

const customProviderName = "custom"

func publicProviderNames() []string {
	names := providercatalog.EmbeddedNames()
	for name := range providers.GetBuiltInProviders() {
		names = append(names, name)
	}
	return names
}

func publicProviderName(name string) string {
	if name == "" || slices.Contains(publicProviderNames(), name) {
		return name
	}
	return customProviderName
}
