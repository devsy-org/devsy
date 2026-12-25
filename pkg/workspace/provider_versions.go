package workspace

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

// ListProviderVersions returns available versions for the named provider, newest first.
// Returns provider.ErrVersionListUnsupported when the source type can't be enumerated.
func ListProviderVersions(
	devsyConfig *config.Config,
	providerName string,
	opts provider.ListVersionsOptions,
) ([]provider.ProviderVersion, error) {
	source, err := ResolveProviderSource(devsyConfig, providerName)
	if err != nil {
		return nil, fmt.Errorf("resolve provider source: %w", err)
	}
	versions, err := provider.ListVersionsForSourceCached(providerName, source, opts)
	if err != nil {
		return nil, err
	}
	return provider.MarkCurrent(versions, source), nil
}

// SetProviderVersion switches the provider to the given tag.
func SetProviderVersion(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName, tag string,
) error {
	source, err := ResolveProviderSource(devsyConfig, providerName)
	if err != nil {
		return fmt.Errorf("resolve provider source: %w", err)
	}
	rewritten, err := provider.RewriteSourceTag(source, tag)
	if err != nil {
		return err
	}
	_, err = UpdateProvider(ctx, devsyConfig, providerName, rewritten)
	return err
}
