package workspace

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	rollbackProvider   = "sample"
	rollbackRepository = "example/devsy-provider-sample"
	rollbackOlder      = "v1.5.0"
	rollbackNewer      = "v1.6.0"
)

func rollbackConfig(ref, previous string) *provider.ProviderConfig {
	return &provider.ProviderConfig{
		Name:    rollbackProvider,
		Version: ref,
		Exec:    provider.ProviderCommands{Command: []string{updateNoopCommand}},
		Source: provider.ProviderSource{
			Github:      rollbackRepository,
			ResolvedRef: ref,
			PreviousRef: previous,
		},
	}
}

func TestUpdateRecordsTheVersionItReplaces(t *testing.T) {
	setupTestPathManager(t)
	require.NoError(
		t,
		provider.SaveProviderConfig(testDefaultContext, rollbackConfig(rollbackOlder, "")),
	)

	replacement := rollbackConfig(rollbackNewer, "")
	recordPreviousVersion(testDefaultContext, replacement)
	assert.Equal(t, rollbackOlder, replacement.Source.PreviousRef)
}

func TestFetchingTheSameVersionAgainKeepsTheRecordedOne(t *testing.T) {
	setupTestPathManager(t)
	require.NoError(
		t,
		provider.SaveProviderConfig(
			testDefaultContext,
			rollbackConfig(rollbackNewer, rollbackOlder),
		),
	)

	replacement := rollbackConfig(rollbackNewer, "")
	recordPreviousVersion(testDefaultContext, replacement)
	assert.Equal(t, rollbackOlder, replacement.Source.PreviousRef)
}

func TestSourcesWithoutReleasesRecordNothing(t *testing.T) {
	setupTestPathManager(t)
	require.NoError(
		t,
		provider.SaveProviderConfig(testDefaultContext, rollbackConfig(rollbackOlder, "")),
	)

	replacement := rollbackConfig(rollbackNewer, "")
	replacement.Source = provider.ProviderSource{File: compatibilityFile}
	recordPreviousVersion(testDefaultContext, replacement)
	assert.Empty(t, replacement.Source.PreviousRef)
}

func TestRollbackWithoutARecordedVersionSaysWhatToDo(t *testing.T) {
	setupTestPathManager(t)
	require.NoError(
		t,
		provider.SaveProviderConfig(testDefaultContext, rollbackConfig(rollbackOlder, "")),
	)
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts: map[string]*config.ContextConfig{testDefaultContext: {
			Providers: map[string]*config.ProviderConfig{rollbackProvider: {}},
		}},
	}

	_, _, err := RollbackProvider(context.Background(), devsyConfig, rollbackProvider)
	require.ErrorContains(t, err, "no earlier version of provider sample is recorded")
}

func TestAuthorCannotSetThePreviousVersion(t *testing.T) {
	setupTestPathManager(t)
	parsed, err := parseAndValidateProvider(ProviderParams{
		DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
		Raw: []byte(
			"name: sample\nexec:\n  command: echo\nsource:\n  previousRef: v0.0.1\n",
		),
		Source: compatibilitySource(),
	})
	require.NoError(t, err)
	assert.Empty(t, parsed.Source.PreviousRef)
}

func TestAnotherRepositoryRecordsNothing(t *testing.T) {
	setupTestPathManager(t)
	require.NoError(
		t,
		provider.SaveProviderConfig(testDefaultContext, rollbackConfig(rollbackOlder, "")),
	)

	replacement := rollbackConfig(rollbackNewer, "")
	replacement.Source.Github = "example/another-provider"
	recordPreviousVersion(testDefaultContext, replacement)
	assert.Empty(t, replacement.Source.PreviousRef)
}
