package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	compatibilityRange    = ">=1.34.0"
	compatibilityProvider = "needs-newer"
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

func requireIncompatible(t *testing.T, err error) {
	t.Helper()
	var cliErr *clierr.CLIError
	require.True(t, errors.As(err, &cliErr), "got %v", err)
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
		Source:       &provider.ProviderSource{File: "/tmp/provider.yaml", Raw: "/tmp/provider.yaml"},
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
		Source:       &provider.ProviderSource{File: "/tmp/provider.yaml", Raw: "/tmp/provider.yaml"},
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
		Source:      &provider.ProviderSource{File: "/tmp/provider.yaml", Raw: "/tmp/provider.yaml"},
	})

	requireIncompatible(t, err)
	providerDir, dirErr := provider.GetProviderDir(testDefaultContext, compatibilityProvider)
	require.NoError(t, dirErr)
	_, statErr := os.Stat(providerDir)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}
