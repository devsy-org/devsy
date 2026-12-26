package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const rootFlag = "--root"

func copyManifests(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, m := range manifests {
		data, err := os.ReadFile(filepath.Join("..", "..", m.path))
		require.NoError(t, err)
		path := filepath.Join(root, m.path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	return root
}

func TestStampWritesEveryManifest(t *testing.T) {
	root := copyManifests(t)

	var out strings.Builder
	require.NoError(t, run([]string{rootFlag, root, "--version", "1.2.3"}, &out))
	assert.Equal(t, "1.2.3\n", out.String())

	for _, m := range manifests {
		data, err := os.ReadFile(filepath.Join(root, m.path))
		require.NoError(t, err)
		assert.Contains(t, string(data), `1.2.3"`, m.path)
		assert.NotContains(t, string(data), `0.0.0"`, m.path)
	}
}

func TestStampDefaultsToTheVersionFile(t *testing.T) {
	root := copyManifests(t)
	path := filepath.Join(root, "sdk", "VERSION")
	require.NoError(t, os.WriteFile(path, []byte("0.4.2\n"), 0o600))

	var out strings.Builder
	require.NoError(t, run([]string{rootFlag, root}, &out))

	assert.Equal(t, "0.4.2\n", out.String())
}

func TestVersionFileIsValid(t *testing.T) {
	version, err := resolve(filepath.Join("..", ".."), "")

	require.NoError(t, err)
	assert.Regexp(t, versionPattern, version)
}

func TestStampRefusesBadVersions(t *testing.T) {
	root := copyManifests(t)

	for _, version := range []string{"v0.1.0", "0.1", "0.1.0-rc.1", "2.0.0", "01.0.0"} {
		assert.Error(t, run([]string{rootFlag, root, "--version", version}, io.Discard), version)
	}
}
