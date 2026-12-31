package build

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
	"github.com/stretchr/testify/require"
)

func TestStageDockerfileIgnoreNestedFeatures(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "Custom.Dockerfile")
	const relative = "nested/.devsy-internal/Dockerfile-with-features"
	generated := filepath.Join(root, relative)
	require.NoError(t, os.MkdirAll(filepath.Dir(generated), 0o700))
	const suffix = ".dockerignore"
	require.NoError(t, os.WriteFile(original+suffix, []byte("nested\n"), 0o600))
	require.NoError(t, StageDockerfileIgnore(original, generated, relative))
	data, err := os.ReadFile(filepath.Clean(generated + suffix))
	require.NoError(t, err)
	patterns, err := ignorefile.ReadAll(bytes.NewReader(data))
	require.NoError(t, err)
	for name, excluded := range map[string]bool{
		"nested/.devsy-internal/tool/install.sh": false,
		"nested/other.txt":                       true,
		relative + suffix:                        true,
	} {
		ignored, err := patternmatcher.MatchesOrParentMatches(name, patterns)
		require.NoError(t, err)
		require.Equal(t, excluded, ignored, name)
	}
}

func TestStageDockerfileIgnoreSeparateContext(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "Service.Dockerfile")
	generated := filepath.Join(root, "Dockerfile-with-features")
	const relative = "../Dockerfile-with-features"
	const suffix = ".dockerignore"
	require.NoError(t, StageDockerfileIgnore(original, generated, relative))
	require.NoFileExists(t, generated+suffix)
	for _, rules := range []string{"ignored\n", ""} {
		require.NoError(t, os.WriteFile(original+suffix, []byte(rules), 0o600))
		require.NoError(t, StageDockerfileIgnore(original, generated, relative))
		data, err := os.ReadFile(filepath.Clean(generated + suffix))
		require.NoError(t, err)
		require.Equal(t, rules, string(data))
	}
}
