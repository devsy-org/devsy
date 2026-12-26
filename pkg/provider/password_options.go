package provider

import (
	"maps"
	"strings"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
)

var MaskedOptionValue = strings.Repeat("*", 8)

func MaskPasswordValues(
	values map[string]config.OptionValue,
	definitions map[string]*types.Option,
) map[string]config.OptionValue {
	masked := maps.Clone(values)
	for name, value := range masked {
		definition := definitions[name]
		if value.Value == "" || definition != nil && !definition.Password {
			continue
		}
		value.Value = MaskedOptionValue
		masked[name] = value
	}
	return masked
}

func MaskPasswordDefaults(definitions map[string]*types.Option) map[string]*types.Option {
	masked := maps.Clone(definitions)
	for name, definition := range masked {
		if definition == nil || !definition.Password || definition.Default == "" {
			continue
		}
		copied := *definition
		copied.Default = MaskedOptionValue
		masked[name] = &copied
	}
	return masked
}

func OptionDefinitionsFor(devsyConfig *config.Config, name string) map[string]*types.Option {
	definitions := map[string]*types.Option{}
	if providerConfig, err := LoadProviderConfig(devsyConfig.DefaultContext, name); err == nil {
		maps.Copy(definitions, providerConfig.Options)
	}
	maps.Copy(definitions, devsyConfig.DynamicProviderOptionDefinitions(name))
	return definitions
}
