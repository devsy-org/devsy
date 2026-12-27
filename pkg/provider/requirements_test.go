package provider

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	needs134      = ">=1.34.0"
	tagTwo        = "v2.0.0"
	tagOneSix     = "v1.6.0"
	tagOneFiveOne = "v1.5.1"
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
		{"newer than minimum", needs134, "v1.35.2", true},
		{"exactly the minimum", needs134, "1.34.0", true},
		{"older than minimum", needs134, "v1.33.0", false},
		{"pre-release counts as its final version", needs134, "v1.34.0-beta.1", true},
		{"pre-release of an older version", needs134, "v1.33.0-beta.2", false},
		{"development build", needs134, "v0.0.0", true},
		{"version that cannot be read", needs134, "main", true},
		{"upper bound", ">=1.34.0 <2.0.0", tagTwo, false},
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
	manifest := strings.Replace(requiresManifest, "RANGE", needs134, 1)
	parsed, err := ParseProvider(strings.NewReader(manifest))
	require.NoError(t, err)
	assert.Equal(t, needs134, parsed.Requires.DevsyRange())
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
		Version:  tagOneSix,
		Requires: &ProviderRequirements{Devsy: needs134},
	}

	require.NoError(t, CheckCompatibility(config, "v1.34.0"))
	require.NoError(t, CheckCompatibility(&ProviderConfig{Name: "plain"}, "v1.0.0"))

	err := CheckCompatibility(config, "v1.33.0")
	var cliErr *clierr.CLIError
	require.ErrorAs(t, err, &cliErr)
	assert.Equal(t, clierr.CodeProviderIncompatible, cliErr.Code)
	assert.Equal(
		t,
		"Provider sample v1.6.0 needs Devsy >=1.34.0, and this is Devsy 1.33.0.",
		cliErr.Message,
	)
	assert.Equal(t, needs134, cliErr.Context["requires"])
	assert.Equal(t, "1.33.0", cliErr.Context["devsyVersion"])
}

func TestMarkCompatibilityAndUpdateChoice(t *testing.T) {
	versions := []ProviderVersion{
		{Tag: tagTwo},
		{Tag: tagOneSix},
		{Tag: tagOneFiveOne},
		{Tag: "v1.5.0"},
	}
	requirement := func(tag string) string {
		switch tag {
		case tagTwo:
			return ">=2.0.0"
		case tagOneSix:
			return needs134
		}
		return ""
	}

	marked := MarkCompatibility(versions, requirement, "v1.33.0")
	assert.True(t, marked[0].Incompatible())
	assert.True(t, marked[1].Incompatible())
	assert.Equal(t, needs134, marked[1].Requires)
	assert.False(t, marked[2].Incompatible())
	assert.Nil(t, marked[2].Compatible)

	result := BuildVersionCheckResult("v1.5.0", marked)
	assert.Equal(t, tagOneFiveOne, result.Latest)
	assert.True(t, result.UpdateAvailable)
	assert.Equal(t, tagTwo, result.Blocked)
	assert.Equal(t, ">=2.0.0", result.BlockedRequires)

	result = BuildVersionCheckResult(tagOneFiveOne, marked)
	assert.False(t, result.UpdateAvailable)
	assert.Equal(t, tagTwo, result.Blocked)

	fits := MarkCompatibility(
		[]ProviderVersion{{Tag: tagOneSix}, {Tag: tagOneFiveOne}},
		requirement,
		"v1.34.0",
	)
	result = BuildVersionCheckResult(tagOneFiveOne, fits)
	assert.Equal(t, tagOneSix, result.Latest)
	assert.Empty(t, result.Blocked)
	require.NotNil(t, fits[0].Compatible)
	assert.True(t, *fits[0].Compatible)
}
