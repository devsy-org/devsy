package template

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/stretchr/testify/require"
)

func writeDevcontainer(t *testing.T, data []byte) (string, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".devcontainer")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "devcontainer.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return root, path
}

func TestAddFeaturesRefusesDeeplyNestedDevcontainer(t *testing.T) {
	hostile := []byte(strings.Repeat("[", 1048574))
	root, path := writeDevcontainer(t, hostile)

	err := addFeaturesToDevcontainer(root, []string{"ghcr.io/devcontainers/features/go:1"})
	require.ErrorIs(t, err, jsoncdepth.ErrTooDeep)

	after, readErr := os.ReadFile(filepath.Clean(path))
	require.NoError(t, readErr)
	require.Equal(t, hostile, after)
}

func TestAddFeaturesStillEditsNormalDevcontainer(t *testing.T) {
	root, path := writeDevcontainer(t, []byte(`{
		// base image
		"image": "ubuntu:22.04",
	}`))

	err := addFeaturesToDevcontainer(root, []string{"ghcr.io/devcontainers/features/go:1"})
	require.NoError(t, err)

	after, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	require.Contains(t, string(after), "ghcr.io/devcontainers/features/go:1")
	require.Contains(t, string(after), "ubuntu:22.04")
}
