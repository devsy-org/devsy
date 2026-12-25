package workspace

import (
	"context"
	"strings"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/providercatalog"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

var loadProviderCatalog = providercatalog.Load

func checkCatalogStatus(
	ctx context.Context,
	providerSourceRaw string,
	source *provider.ProviderSource,
) error {
	name, _ := provider.SplitSourceAndTag(providerSourceRaw)
	if source == nil || source.Github == "" || strings.ContainsAny(name, `/\.:`) {
		return nil
	}
	catalog, err := loadProviderCatalog(ctx)
	if err != nil {
		log.Debugf("load provider catalog: %v", err)
		return nil
	}
	entry, ok := catalog.Entry(name)
	if !ok {
		return nil
	}
	return catalogStatusError(entry)
}

func catalogStatusError(entry providercatalog.Entry) error {
	switch entry.Status {
	case providercatalog.StatusRetired:
		return clierr.NewProviderRetired(
			entry.Name,
			entry.ReplacedBy,
			entry.Message,
			entry.Source,
		)
	case providercatalog.StatusDeprecated:
		warning := "Provider " + entry.Name + " is deprecated."
		if entry.Message != "" {
			warning += " " + entry.Message
		}
		if entry.ReplacedBy != "" {
			warning += " Its replacement is " + entry.ReplacedBy + "."
		}
		log.Warnf("%s", warning)
	}
	return nil
}
