package provider

import (
	"errors"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const requiresManifest = `name: sample
version: v1.6.0
requires:
  devsy: "RANGE"
exec:
  command: echo
`

func TestSatisfiesDevsyRange(t *testing.T) {
	cases := []struct {
		name         string
		versionRange string
		devsy        string
		want         bool
	}{
		{"no requirement", "", "v1.0.0", true},
		{"newer than minimum", ">=1.34.0", "v1.35.2", true},
		{"exactly the minimum", ">=1.34.0", "1.34.0", true},
		{"older than minimum", ">=1.34.0", "v1.33.0", false},
		{"pre-release counts as its final version", ">=1.34.0", "v1.34.0-beta.1", true},
		{"pre-release of an older version", ">=1.34.0", "v1.33.0-beta.2", false},
		{"development build", ">=1.34.0", "v0.0.0", true},
		{"version that cannot be read", ">=1.34.0", "main", true},
		{"upper bound", ">=1.34.0 <2.0.0", "v2.0.0", false},
		{"inside both bounds", ">=1.34.0 <2.0.0", "v1.40.0", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SatisfiesDevsyRange(tc.versionRange, tc.devsy)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseProviderReadsRequires(t *testing.T) {
	manifest := strings.Replace(requiresManifest, "RANGE", ">=1.34.0", 1)
	parsed, err := ParseProvider(strings.NewReader(manifest))
	require.NoError(t, err)
	assert.Equal(t, ">=1.34.0", parsed.Requires.DevsyRange())
}

func TestParseProviderRejectsUnreadableRange(t *testing.T) {
	manifest := strings.Replace(requiresManifest, "RANGE", "the newest", 1)
	_, err := ParseProvider(strings.NewReader(manifest))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires.devsy")
}

func TestCheckCompatibilityReportsWhatIsNeeded(t *testing.T) {
	config := &ProviderConfig{
		Name:     "sample",
		Version:  "v1.6.0",
		Requires: &ProviderRequirements{Devsy: ">=1.34.0"},
	}

	require.NoError(t, CheckCompatibility(config, "v1.34.0"))
	require.NoError(t, CheckCompatibility(&ProviderConfig{Name: "plain"}, "v1.0.0"))

	err := CheckCompatibility(config, "v1.33.0")
	var cliErr *clierr.CLIError
	require.True(t, errors.As(err, &cliErr))
	assert.Equal(t, clierr.CodeProviderIncompatible, cliErr.Code)
	assert.Equal(t, "Provider sample v1.6.0 needs Devsy >=1.34.0, and this is Devsy 1.33.0.", cliErr.Message)
	assert.Equal(t, ">=1.34.0", cliErr.Context["requires"])
	assert.Equal(t, "1.33.0", cliErr.Context["devsyVersion"])
}

func TestMarkCompatibilityAndUpdateChoice(t *testing.T) {
	versions := []ProviderVersion{{Tag: "v2.0.0"}, {Tag: "v1.6.0"}, {Tag: "v1.5.1"}, {Tag: "v1.5.0"}}
	requirement := func(tag string) string {
		switch tag {
		case "v2.0.0":
			return ">=2.0.0"
		case "v1.6.0":
			return ">=1.34.0"
		}
		return ""
	}

	marked := MarkCompatibility(versions, requirement, "v1.33.0")
	assert.True(t, marked[0].Incompatible())
	assert.True(t, marked[1].Incompatible())
	assert.Equal(t, ">=1.34.0", marked[1].Requires)
	assert.False(t, marked[2].Incompatible())
	assert.Nil(t, marked[2].Compatible)

	result := BuildVersionCheckResult("v1.5.0", marked)
	assert.Equal(t, "v1.5.1", result.Latest)
	assert.True(t, result.UpdateAvailable)
	assert.Equal(t, "v2.0.0", result.Blocked)
	assert.Equal(t, ">=2.0.0", result.BlockedRequires)

	result = BuildVersionCheckResult("v1.5.1", marked)
	assert.False(t, result.UpdateAvailable)
	assert.Equal(t, "v2.0.0", result.Blocked)

	fits := MarkCompatibility(
		[]ProviderVersion{{Tag: "v1.6.0"}, {Tag: "v1.5.1"}},
		requirement,
		"v1.34.0",
	)
	result = BuildVersionCheckResult("v1.5.1", fits)
	assert.Equal(t, "v1.6.0", result.Latest)
	assert.Empty(t, result.Blocked)
	require.NotNil(t, fits[0].Compatible)
	assert.True(t, *fits[0].Compatible)
}
