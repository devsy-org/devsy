package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

	require.NoError(t, run([]string{"--root", root, "--version", "1.2.3"}))

	for _, m := range manifests {
		data, err := os.ReadFile(filepath.Join(root, m.path))
		require.NoError(t, err)
		assert.Contains(t, string(data), `1.2.3"`, m.path)
		assert.NotContains(t, string(data), `0.0.0"`, m.path)
	}
}

func TestStampRefusesBadVersions(t *testing.T) {
	root := copyManifests(t)

	for _, version := range []string{"", "v0.1.0", "0.1", "0.1.0-rc.1", "2.0.0", "01.0.0"} {
		assert.Error(t, run([]string{"--root", root, "--version", version}), version)
	}
}
