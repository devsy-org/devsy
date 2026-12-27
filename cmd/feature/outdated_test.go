package feature

import (
	"bytes"
	"testing"

	pkgfeature "github.com/devsy-org/devsy/internal/devcontainer/feature"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	value100 = "1.0.0"
)

func TestParseSemver_BareMajor(t *testing.T) {
	v, err := parseSemver("2")
	require.NoError(t, err)
	assert.Equal(t, uint64(2), v.Major)
	assert.Equal(t, uint64(0), v.Minor)
	assert.Equal(t, uint64(0), v.Patch)
}

func TestParseSemver_MajorMinor(t *testing.T) {
	v, err := parseSemver("1.21")
	require.NoError(t, err)
	assert.Equal(t, uint64(1), v.Major)
	assert.Equal(t, uint64(21), v.Minor)
	assert.Equal(t, uint64(0), v.Patch)
}

func TestParseSemver_Full(t *testing.T) {
	v, err := parseSemver("3.2.1")
	require.NoError(t, err)
	assert.Equal(t, uint64(3), v.Major)
	assert.Equal(t, uint64(2), v.Minor)
	assert.Equal(t, uint64(1), v.Patch)
}

func TestParseSemver_Invalid(t *testing.T) {
	_, err := parseSemver("abc")
	assert.Error(t, err)
}

func TestCheckFeatureVersion_SkipsLocalPath(t *testing.T) {
	_, ok := checkFeatureVersion("./local-feature", "")
	assert.False(t, ok)
}

func TestCheckFeatureVersion_SkipsRelativePath(t *testing.T) {
	_, ok := checkFeatureVersion("../relative-feature", "")
	assert.False(t, ok)
}

func TestCheckFeatureVersion_SkipsHTTPURL(t *testing.T) {
	_, ok := checkFeatureVersion("https://example.com/feature.tgz", "")
	assert.False(t, ok)
}

func TestCheckFeatureVersion_SkipsHTTPURLLowercase(t *testing.T) {
	_, ok := checkFeatureVersion("http://example.com/feature.tgz", "")
	assert.False(t, ok)
}

func TestIsOCIFeatureID(t *testing.T) {
	assert.False(t, pkgfeature.IsOCIFeatureID("./my-feature"))
	assert.False(t, pkgfeature.IsOCIFeatureID("../my-feature"))
	assert.False(t, pkgfeature.IsOCIFeatureID("https://example.com/feature.tgz"))
	assert.False(t, pkgfeature.IsOCIFeatureID("http://example.com/feature.tgz"))
	assert.True(t, pkgfeature.IsOCIFeatureID("ghcr.io/devcontainers/features/go:1.21"))
}

func TestParseFeatureTag_ValidOCI(t *testing.T) {
	tag, ok := parseFeatureTag("ghcr.io/devcontainers/features/go:1.21")
	assert.True(t, ok)
	assert.Equal(t, "1.21", tag.TagStr())
}

func TestParseFeatureTag_InvalidReference(t *testing.T) {
	_, ok := parseFeatureTag(":::invalid")
	assert.False(t, ok)
}

func TestNewOutdatedCmd_CreatesCommand(t *testing.T) {
	cmd := NewOutdatedCmd(nil)
	assert.Equal(t, "outdated", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
}

func TestPrintOutdatedJSON(t *testing.T) {
	var out bytes.Buffer
	err := printOutdatedJSON(&out, []outdatedEntry{
		{repo: "b/feature", current: "1", wanted: "1", latest: "2"},
		{repo: "a/feature", current: value100, wanted: "1.1.0", latest: "1.1.0"},
	})
	require.NoError(t, err)
	assert.JSONEq(
		t,
		`[{"feature":"a/feature","current":"1.0.0","wanted":"1.1.0","latest":"1.1.0"},`+
			`{"feature":"b/feature","current":"1","wanted":"1","latest":"2"}]`,
		out.String(),
	)
}

func TestPrintOutdatedJSON_EmptyIsArray(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, printOutdatedJSON(&out, nil))
	assert.JSONEq(t, `[]`, out.String())
}
