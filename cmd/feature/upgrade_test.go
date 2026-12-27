package feature

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testFeatureGo     = "ghcr.io/devcontainers/features/go"
	testFeatureGoV121 = "1.21"
	testFeatureGoV123 = "1.23"
)

func TestNewUpgradeCmd_CreatesCommand(t *testing.T) {
	cmd := NewUpgradeCmd(nil)
	assert.Equal(t, "upgrade [feature...]", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
}

func TestNewUpgradeCmd_HasDryRunFlag(t *testing.T) {
	cmd := NewUpgradeCmd(nil)
	flag := cmd.Flags().Lookup(names.DryRun)
	require.NotNil(t, flag)
	assert.Equal(t, "false", flag.DefValue)
}

func TestNewUpgradeCmd_HasWorkspaceFolderFlag(t *testing.T) {
	cmd := NewUpgradeCmd(nil)
	flag := cmd.Flags().Lookup(names.WorkspaceFolder)
	require.NotNil(t, flag)
}

func TestNewUpgradeCmd_HasConfigFlag(t *testing.T) {
	cmd := NewUpgradeCmd(nil)
	flag := cmd.Flags().Lookup(names.Config)
	require.NotNil(t, flag)
}

func TestNormalizeFeatureRef_WithTag(t *testing.T) {
	result := normalizeFeatureRef(testFeatureGo + ":" + testFeatureGoV121)
	assert.Equal(t, testFeatureGo, result)
}

func TestNormalizeFeatureRef_WithoutTag(t *testing.T) {
	result := normalizeFeatureRef(testFeatureGo)
	assert.Equal(t, testFeatureGo, result)
}

func TestNormalizeFeatureRef_BarePort(t *testing.T) {
	result := normalizeFeatureRef("localhost:5000")
	assert.Equal(t, "localhost:5000", result)
}

func TestNormalizeFeatureRef_Cases(t *testing.T) {
	const registryPath = "localhost:5000/features/go"
	tests := []struct {
		name string
		ref  string
		want string
	}{
		{"registry port without tag keeps the port", registryPath, registryPath},
		{"registry port with tag drops only the tag", registryPath + ":1.21", registryPath},
		{"trailing colon is dropped", testFeatureGo + ":", testFeatureGo},
		{"empty ref", "", ""},
		{"leading colon is kept", ":1.21", ":1.21"},
		{"tag on a name without a slash is kept", "go:1.21", "go:1.21"},
		{"last colon splits the ref", testFeatureGo + ":1.21:extra", testFeatureGo + ":1.21"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, normalizeFeatureRef(tt.ref))
		})
	}
}

func TestMatchesTarget_ExactMatch(t *testing.T) {
	targets := map[string]bool{testFeatureGo: true}
	assert.True(t, matchesTarget(testFeatureGo+":"+testFeatureGoV121, targets))
}

func TestMatchesTarget_NoMatch(t *testing.T) {
	targets := map[string]bool{"ghcr.io/devcontainers/features/node": true}
	assert.False(t, matchesTarget(testFeatureGo+":"+testFeatureGoV121, targets))
}

func TestMatchesTarget_FullRefWithTag(t *testing.T) {
	targets := map[string]bool{testFeatureGo: true}
	assert.True(t, matchesTarget(testFeatureGo+":"+testFeatureGoV121, targets))
}

func TestMatchesTarget_RawFeatureID(t *testing.T) {
	targets := map[string]bool{testFeatureGo + ":" + testFeatureGoV121: true}
	assert.True(t, matchesTarget(testFeatureGo+":"+testFeatureGoV121, targets))
}

func TestUpgradeCmd_FindUpgradeable_FiltersTargets(t *testing.T) {
	cmd := &UpgradeCmd{}
	features := map[string]any{
		"./local-feature": map[string]any{},
	}

	results := cmd.findUpgradeable(features, nil, nil)
	assert.Empty(t, results)
}

func goEntry() outdatedEntry {
	return outdatedEntry{
		id:     testFeatureGo + ":" + testFeatureGoV121,
		pin:    testFeatureGoV121,
		latest: "1.23.4",
	}
}

const (
	testMinorRelease = "1.2.0"
	testNextRelease  = "1.3.1"
	testMajorRelease = "2.0.0"
)

type compareCase struct {
	name, pin, locked string
	outdated          bool
	current, wanted   string
	raised            string
}

var compareCases = []compareCase{
	{
		name: "major pin behind a new major", pin: "1", locked: testMinorRelease, outdated: true,
		current: testMinorRelease, wanted: testNextRelease, raised: "2",
	},
	{name: "newest major already locked", pin: "2", locked: testMajorRelease},
	{name: "newest major without a lockfile", pin: "2"},
	{
		name: "stale lock under the newest major", pin: "2", locked: "1.9.0", outdated: true,
		current: "1.9.0", wanted: testMajorRelease,
	},
	{
		name: "minor pin keeps its precision", pin: "1.2", outdated: true,
		current: testMinorRelease, wanted: testMinorRelease, raised: "2.0",
	},
	{
		name: "exact pin", pin: testNextRelease, outdated: true,
		current: testNextRelease, wanted: testNextRelease, raised: testMajorRelease,
	},
	{
		name: "latest tag follows the lockfile", pin: tagLatest, locked: testNextRelease,
		outdated: true, current: testNextRelease, wanted: testMajorRelease,
	},
	{name: "named tag is left alone", pin: "nightly"},
}

func TestCompareVersions(t *testing.T) {
	tags := []string{
		"1", "1.2", testMinorRelease, "1.3", testNextRelease,
		"2", "2.0", testMajorRelease, "3.0.0-rc.1", tagLatest,
	}
	for _, tt := range compareCases {
		t.Run(tt.name, func(t *testing.T) {
			entry, outdated := compareVersions(tt.pin, tt.locked, tags)
			assert.Equal(t, tt.outdated, outdated)
			assert.Equal(t, tt.current, entry.current)
			assert.Equal(t, tt.wanted, entry.wanted)
			raised, _ := raisedPin(entry)
			assert.Equal(t, tt.raised, raised)
		})
	}
}

func TestUpgradeCmd_ApplyUpgrades_LeavesLongerTagsAlone(t *testing.T) {
	configPath := writeTestConfig(t, `{"features": {"a/b:1": {}, "a/b:1.2.3": {}}}`)

	cmd := &UpgradeCmd{}
	require.NoError(t, cmd.applyUpgrades(configPath, []outdatedEntry{
		{id: "a/b:1", pin: "1", latest: "2.0.0"},
	}))

	result, err := os.ReadFile(configPath) //nolint:gosec // G304 -- test file
	require.NoError(t, err)
	assert.JSONEq(t, `{"features": {"a/b:2": {}, "a/b:1.2.3": {}}}`, string(result))
}

func writeTestConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "devcontainer.json")

	err := os.WriteFile(configPath, []byte(content), 0o644) //nolint:gosec // G306
	require.NoError(t, err)

	return configPath
}

func TestUpgradeCmd_ApplyUpgrades_WritesFile(t *testing.T) {
	configPath := writeTestConfig(t, `{
  "features": {
    "ghcr.io/devcontainers/features/go:1.21": {},
    "ghcr.io/devcontainers/features/node:18": {}
  }
}`)

	cmd := &UpgradeCmd{}
	outdated := []outdatedEntry{
		goEntry(),
	}

	err := cmd.applyUpgrades(configPath, outdated)
	require.NoError(t, err)

	result, err := os.ReadFile(configPath) //nolint:gosec // G304 -- test file
	require.NoError(t, err)

	assert.Contains(t, string(result), testFeatureGo+":"+testFeatureGoV123+`"`)
	assert.Contains(t, string(result), "ghcr.io/devcontainers/features/node:18")
	assert.NotContains(t, string(result), testFeatureGo+":"+testFeatureGoV121)
}

func TestUpgradeCmd_ApplyUpgrades_PreservesFormatting(t *testing.T) {
	configPath := writeTestConfig(t, `{
  // This is a comment
  "features": {
    "ghcr.io/devcontainers/features/go:1.21": {}
  }
}`)

	cmd := &UpgradeCmd{}
	outdated := []outdatedEntry{
		goEntry(),
	}

	err := cmd.applyUpgrades(configPath, outdated)
	require.NoError(t, err)

	result, err := os.ReadFile(configPath) //nolint:gosec // G304 -- test file
	require.NoError(t, err)

	assert.Contains(t, string(result), "// This is a comment")
	assert.Contains(t, string(result), testFeatureGo+":"+testFeatureGoV123+`"`)
}

func TestUpgradeCmd_ApplyUpgrades_MultipleFeatures(t *testing.T) {
	configPath := writeTestConfig(t, `{
  "features": {
    "ghcr.io/devcontainers/features/go:1.21": {},
    "ghcr.io/devcontainers/features/node:18": {}
  }
}`)

	cmd := &UpgradeCmd{}
	outdated := []outdatedEntry{
		goEntry(),
		{id: "ghcr.io/devcontainers/features/node:18", pin: "18", latest: "22.1.0"},
	}

	err := cmd.applyUpgrades(configPath, outdated)
	require.NoError(t, err)

	result, err := os.ReadFile(configPath) //nolint:gosec // G304 -- test file
	require.NoError(t, err)

	assert.Contains(t, string(result), testFeatureGo+":"+testFeatureGoV123+`"`)
	assert.Contains(t, string(result), `ghcr.io/devcontainers/features/node:22"`)
}
