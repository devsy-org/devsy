package workspace

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/providercatalog"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	retiredName   = "old"
	retiredSource = "devsy-org/devsy-provider-old"
)

func retiredEntry() providercatalog.Entry {
	return providercatalog.Entry{
		Name:       retiredName,
		Source:     retiredSource,
		Status:     providercatalog.StatusRetired,
		ReplacedBy: "new",
		Message:    "The service closed.",
	}
}

func TestRetiredProviderIsRefusedWithItsReplacement(t *testing.T) {
	err := catalogStatusError(retiredEntry())

	var cliErr *clierr.CLIError
	require.ErrorAs(t, err, &cliErr)
	assert.Equal(t, clierr.CodeProviderRetired, cliErr.Code)
	assert.Equal(
		t,
		"Provider old is retired and gets no more releases. The service closed.",
		cliErr.Message,
	)
	assert.Contains(t, cliErr.Hint, "devsy provider add new")
	assert.Contains(t, cliErr.Hint, "devsy provider add "+retiredSource)
}

func TestDeprecatedProviderStillInstalls(t *testing.T) {
	entry := retiredEntry()
	entry.Status = providercatalog.StatusDeprecated

	require.NoError(t, catalogStatusError(entry))
}

func TestOnlyShortNamesAreCheckedAgainstTheList(t *testing.T) {
	calls := 0
	previous := loadProviderCatalog
	loadProviderCatalog = func(context.Context) (*providercatalog.Catalog, error) {
		calls++
		return nil, context.Canceled
	}
	t.Cleanup(func() { loadProviderCatalog = previous })
	github := &provider.ProviderSource{Github: retiredSource}

	for _, raw := range []string{retiredSource, "github.com/" + retiredSource, "./provider.yaml"} {
		require.NoError(t, checkCatalogStatus(context.Background(), raw, github))
	}
	builtIn := &provider.ProviderSource{Internal: true}
	require.NoError(t, checkCatalogStatus(context.Background(), "docker", builtIn))
	assert.Zero(t, calls)

	require.NoError(t, checkCatalogStatus(context.Background(), retiredName+"@v1.0.0", github))
	assert.Equal(t, 1, calls)
}
