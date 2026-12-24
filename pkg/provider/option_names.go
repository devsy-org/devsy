package provider

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

func ResolveOptionNames(
	providerConfig *ProviderConfig,
	options map[string]string,
) (map[string]string, error) {
	if providerConfig == nil {
		return options, nil
	}
	resolved := make(map[string]string, len(options))
	for _, name := range slices.Sorted(maps.Keys(options)) {
		target := declaredOptionName(providerConfig, name)
		if _, given := options[target]; given && target != name {
			return nil, fmt.Errorf(
				"options %q and %q set the same value, give only one",
				name,
				target,
			)
		}
		resolved[target] = options[name]
	}
	return resolved, nil
}

func declaredOptionName(providerConfig *ProviderConfig, name string) string {
	if _, ok := providerConfig.Options[name]; ok {
		return name
	}
	prefix := strings.ToUpper(strings.ReplaceAll(providerConfig.Name, "-", "_")) + "_"
	if _, ok := providerConfig.Options[prefix+name]; ok {
		return prefix + name
	}
	return name
}
