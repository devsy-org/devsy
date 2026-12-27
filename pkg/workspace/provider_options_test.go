package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

func TestRetainedOptionsStayWithTheirSource(t *testing.T) {
	for _, repository := range []string{"acme/one", "acme/two"} {
		t.Run(repository, func(t *testing.T) {
			state := &config.ProviderConfig{
				Options: map[string]config.OptionValue{"TOKEN": {Value: "kept"}},
			}
			devsyConfig := &config.Config{
				DefaultContext: presentationContext,
				Contexts: map[string]*config.ContextConfig{presentationContext: {
					Providers: map[string]*config.ProviderConfig{"box": state},
				}},
			}
			release := func(repo string, options ...string) *provider.ProviderConfig {
				declared := map[string]*types.Option{}
				for _, name := range options {
					declared[name] = &types.Option{}
				}
				return &provider.ProviderConfig{
					Name:    "box",
					Source:  provider.ProviderSource{Github: repo},
					Options: declared,
				}
			}

			retainOldOptions(devsyConfig, release("acme/one"))
			cleanupOldOptions(devsyConfig, release("acme/one"))
			cleanupOldOptions(devsyConfig, release(repository, "TOKEN"))

			_, restored := state.Options["TOKEN"]
			assert.Equal(t, repository == "acme/one", restored)
		})
	}
}
