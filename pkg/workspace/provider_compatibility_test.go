package workspace

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	compatibilityRange    = ">=1.34.0"
	compatibilityProvider = "needs-newer"
	compatibilityFile     = "/tmp/provider.yaml"
)

func runAsDevsy(t *testing.T, devsyVersion string) {
	t.Helper()
	previous := runningDevsyVersion
	runningDevsyVersion = func() string { return devsyVersion }
	t.Cleanup(func() { runningDevsyVersion = previous })
}

func requiringManifest(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := json.Marshal(&provider.ProviderConfig{
		Name:     name,
		Version:  "v1.6.0",
		Requires: &provider.ProviderRequirements{Devsy: compatibilityRange},
		Exec:     provider.ProviderCommands{Command: []string{updateNoopCommand}},
	})
	require.NoError(t, err)
	return raw
}

func compatibilitySource() *provider.ProviderSource {
	return &provider.ProviderSource{File: compatibilityFile, Raw: compatibilityFile}
}

func requireIncompatible(t *testing.T, err error) {
	t.Helper()
	var cliErr *clierr.CLIError
	require.ErrorAs(t, err, &cliErr)
	require.Equal(t, clierr.CodeProviderIncompatible, cliErr.Code)
	require.Equal(t, compatibilityRange, cliErr.Context["requires"])
	require.Equal(t, "1.33.0", cliErr.Context["devsyVersion"])
}

func TestUpdateRefusesProviderThatNeedsNewerDevsy(t *testing.T) {
	f := newFailedDownloadFixture(t)
	runAsDevsy(t, "v1.33.0")

	_, err := updateProvider(context.Background(), ProviderParams{
		DevsyConfig:  f.config,
		ProviderName: f.name,
		Raw:          requiringManifest(t, f.name),
		Source:       compatibilitySource(),
	})

	requireIncompatible(t, err)
	f.assertPreserved(t)
}

func TestUpdateAcceptsProviderOnceDevsyIsNewEnough(t *testing.T) {
	f := newFailedDownloadFixture(t)
	runAsDevsy(t, "v1.34.0-beta.1")

	updated, err := updateProvider(context.Background(), ProviderParams{
		DevsyConfig:  f.config,
		ProviderName: f.name,
		Raw:          requiringManifest(t, f.name),
		Source:       compatibilitySource(),
	})

	require.NoError(t, err)
	require.Equal(t, compatibilityRange, updated.Requires.DevsyRange())
}

func TestAddRefusesProviderThatNeedsNewerDevsyAndLeavesNothing(t *testing.T) {
	setupTestPathManager(t)
	runAsDevsy(t, "v1.33.0")
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts:       map[string]*config.ContextConfig{testDefaultContext: {}},
	}

	_, err := AddProviderRaw(context.Background(), ProviderParams{
		DevsyConfig: devsyConfig,
		Raw:         requiringManifest(t, compatibilityProvider),
		Source:      compatibilitySource(),
	})

	requireIncompatible(t, err)
	providerDir, dirErr := provider.GetProviderDir(testDefaultContext, compatibilityProvider)
	require.NoError(t, dirErr)
	_, statErr := os.Stat(providerDir)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestInstalledProviderThatNoLongerFitsIsFlagged(t *testing.T) {
	setupTestPathManager(t)
	installed := &provider.ProviderConfig{
		Name:     compatibilityProvider,
		Version:  "v1.6.0",
		Requires: &provider.ProviderRequirements{Devsy: compatibilityRange},
		Exec:     provider.ProviderCommands{Command: []string{updateNoopCommand}},
	}
	require.NoError(t, provider.SaveProviderConfig(testDefaultContext, installed))
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts: map[string]*config.ContextConfig{testDefaultContext: {
			DefaultProvider: compatibilityProvider,
			Providers:       map[string]*config.ProviderConfig{compatibilityProvider: {}},
		}},
	}

	runAsDevsy(t, "v1.33.0")
	found, _, err := LoadProviders(devsyConfig)
	require.NoError(t, err)
	require.Equal(t, compatibilityRange, found.NeedsDevsy)

	runAsDevsy(t, "v1.34.0")
	found, err = FindProvider(devsyConfig, compatibilityProvider)
	require.NoError(t, err)
	require.Empty(t, found.NeedsDevsy)
}
