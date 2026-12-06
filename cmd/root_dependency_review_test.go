package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/dependencytest"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/output"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestDependencyInspectModeAfterParseFailure(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.env = []string{inspectTerminal + "=1"}
	dependencytest.Preserve(t, fixture.root)
	const unknown = "--" + dependencySecret
	cases := []struct {
		name string
		args []string
		json bool
	}{
		{"json flag after error", []string{unknown, inspectJSONArg}, true},
		{"result format after error", []string{unknown, "--result-format", output.ModeJSON}, true},
		{"false json flag", []string{inspectJSONArg, unknown, "--json=false"}, false},
		{
			"flag value is not a preference",
			[]string{unknown, inspectHomeArg, inspectJSONArg},
			false,
		},
		{"terminator is not a preference", []string{unknown, "--", inspectJSONArg}, false},
		{"explicit plain", []string{unknown, "--result-format=plain"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{inspectGroup, inspectCommand}, tc.args...)
			result := fixture.run(t, args...)
			if tc.json {
				checkInspectionError(t, result, inspectInvalid)
				return
			}
			require.Equal(t, 1, result.code)
			require.Empty(t, result.stdout)
			require.Contains(t, result.stderr, "Error: invalid dependency inspection flags")
			require.NotContains(t, result.stderr, dependencySecret)
		})
	}
}

func TestDependencyInspectInvalidInheritedNoStatus(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.env = []string{inspectTerminal + "=1", "DEVSY_NO_STATUS=" + dependencySecret}
	dependencytest.Preserve(t, fixture.root)
	result := fixture.run(t, inspectGroup, inspectCommand, inspectJSONArg)
	checkInspectionError(t, result, "UNKNOWN")
	require.Contains(t, result.stderr, "invalid inherited flag for dependency inspection")
	result = fixture.run(
		t,
		dependencyHelpTopic,
		"--result-format=json",
		"--",
		inspectGroup,
		inspectCommand,
	)
	checkInspectionError(t, result, "UNKNOWN")
	require.Contains(t, result.stderr, "invalid inherited flag for dependency inspection")
	result = fixture.run(t, "--unknown", "other", inspectGroup, inspectCommand, inspectJSONArg)
	checkInspectionError(t, result, "UNKNOWN")
	require.Contains(t, result.stderr, "invalid inherited flag for dependency inspection")
}

func TestDependencyInspectJSONWithProviderFlagBeforeLeaf(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.env = []string{inspectTerminal + "=1"}
	dependencytest.Preserve(t, fixture.root)
	result := fixture.run(t, inspectGroup, "--for-provider", inspectProvider,
		inspectCommand, inspectTool, inspectHomeArg, fixture.home, inspectJSONArg)
	checkInspectionError(t, result, inspectPolicy)
	require.Contains(t, result.stderr, "dependency inspection requires a saved provider")
	result = fixture.run(t, inspectGroup, "--"+dependencySecret, inspectCommand, inspectJSONArg)
	checkInspectionError(t, result, "UNKNOWN")
}

func TestDependencyInspectPublicRevision(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.writeSavedProviders(t)
	first := fixture.run(t, inspectGroup, inspectCommand, inspectTool, inspectHomeArg, fixture.home,
		inspectContextArg, inspectContext, inspectJSONArg).report(t)
	fixture.changed = true
	fixture.writeSavedProviders(t)
	dependencytest.Preserve(t, fixture.root)
	second := fixture.run(t, inspectGroup, inspectCommand, inspectTool, inspectHomeArg, fixture.home,
		inspectContextArg, inspectContext, inspectJSONArg).
		report(t)
	require.Empty(t, first.Items[0].Candidates)
	require.Equal(t, first.Items, second.Items)
	require.Equal(t, first.Target.ConfigRevision, second.Target.ConfigRevision)
	require.Equal(t, first.Target.ProviderConfigRevision, second.Target.ProviderConfigRevision)
}

func TestDependencyInspectExplicitConfig(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.writeSavedProviders(t)
	override := filepath.Join(fixture.root, "other-config.yaml")
	require.NoError(t, os.Rename(filepath.Join(fixture.home, config.ConfigFile), override))
	fixture.env = []string{config.EnvConfig + "=" + override}
	args := []string{
		inspectGroup,
		inspectCommand,
		inspectTool,
		inspectHomeArg,
		fixture.home,
		inspectJSONArg,
	}
	require.Equal(t, inspectDefault, fixture.run(t, args...).report(t).Target.ProviderName)
	intent := filepath.Join(fixture.root, config.ContextDeletionIntentFile)
	require.NoError(t, os.WriteFile(intent, []byte("synthetic intent"), 0o600))
	dependencytest.Preserve(t, fixture.root)
	result := fixture.run(t, args...)
	checkInspectionError(t, result, inspectPolicy)
	require.Contains(t, result.stderr, "context deletion state is unresolved")
}

func TestDependencyInspectRejectsOversizedMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		want string
	}{
		{inspectConfigTopic, (8 << 20) + 1, "cannot read saved Devsy configuration"},
		{"manifest", (2 << 20) + 1, "cannot read the saved provider manifest"},
		{"deletion", (1 << 20) + 1, "context deletion state is unresolved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newInspectionFixture(t)
			fixture.writeSavedProviders(t)
			require.NoError(t, os.Truncate(fixture.metadataPath(t, tc.name), tc.size))
			dependencytest.Preserve(t, fixture.root)
			result := fixture.run(t, inspectGroup, inspectCommand, inspectTool,
				inspectHomeArg, fixture.home, inspectJSONArg)
			checkInspectionError(t, result, inspectPolicy)
			require.Contains(t, result.stderr, tc.want)
		})
	}
}

func (f inspectionFixture) metadataPath(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case inspectConfigTopic:
		return filepath.Join(f.home, config.ConfigFile)
	case "deletion":
		path := filepath.Join(f.home, config.ContextDeletionIntentFile)
		require.NoError(t, os.WriteFile(path, []byte("synthetic intent"), 0o600))
		return path
	default:
		pm := config.NewReadOnlyPathManagerForHome(f.home)
		dir, err := pm.ProviderDir(inspectOther, inspectDefault)
		require.NoError(t, err)
		return filepath.Join(dir, provider.ProviderConfigFile)
	}
}

func TestDependencyRouteLeavesOrdinaryTopicsAlone(t *testing.T) {
	root, _ := buildRoot(false)
	root.InitDefaultHelpFlag()
	root.InitDefaultHelpCmd()
	for _, args := range [][]string{
		{inspectContextArg, inspectGroup, inspectConfigTopic},
		{dependencyHelpTopic, inspectConfigTopic, inspectGroup},
		{inspectCompletion, inspectProviderArg, inspectGroup, inspectConfigTopic, ""},
		{"--", inspectGroup, inspectCommand},
	} {
		require.False(t, resolveDependencyRoute(root, args).active, "%q", args)
	}
}
