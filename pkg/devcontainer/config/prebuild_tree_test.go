package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrebuildHashSelectedNestedLinkRetarget(t *testing.T) {
	const recipe = "FROM alpine\nCOPY selected /src/"
	root := t.TempDir()
	dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
	writeProjectFile(t, root, "selected/first", "same")
	writeProjectFile(t, root, "selected/second", "same")
	link := filepath.Join(root, "selected", "link")
	require.NoError(t, os.Symlink("first", link))

	before := prebuildProjectHash(t, root, dockerfilePath, recipe)
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("second", link))
	require.NotEqual(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("first", link))
	require.Equal(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
}

func TestPrebuildHashSelectedEmptyDirectory(t *testing.T) {
	const recipe = "FROM alpine\nCOPY selected /src/"
	root := t.TempDir()
	dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
	writeProjectFile(t, root, "selected/file", "content")
	writeProjectFile(t, root, ".dockerignore", "selected/ignored\n")
	before := prebuildProjectHash(t, root, dockerfilePath, recipe)

	require.NoError(t, os.Mkdir(filepath.Join(root, "selected", "ignored"), 0o750))
	require.Equal(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
	empty := filepath.Join(root, "selected", "empty")
	require.NoError(t, os.Mkdir(empty, 0o750))
	require.NotEqual(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
	require.NoError(t, os.Remove(empty))
	require.Equal(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
}

func TestPrebuildHashLocalFeatureEmptyDirectory(t *testing.T) {
	const recipe = "FROM alpine"
	root := t.TempDir()
	dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
	writeProjectFile(t, root, ".devcontainer/local/install.sh", "content")
	before := prebuildProjectHash(t, root, dockerfilePath, recipe)
	empty := filepath.Join(root, ".devcontainer", "local", "empty")
	require.NoError(t, os.Mkdir(empty, 0o750))
	require.NotEqual(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
	require.NoError(t, os.Remove(empty))
	require.Equal(t, before, prebuildProjectHash(t, root, dockerfilePath, recipe))
}

func TestPrebuildHashFallbackEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	params := PrebuildHashParams{
		Config:       &DevContainerConfig{},
		ContextPath:  root,
		Architecture: "amd64",
	}
	before, err := CalculatePrebuildHash(params)
	require.NoError(t, err)
	empty := filepath.Join(root, "empty")
	require.NoError(t, os.Mkdir(empty, 0o750))
	after, err := CalculatePrebuildHash(params)
	require.NoError(t, err)
	require.NotEqual(t, before, after)
	require.NoError(t, os.Remove(empty))
	restored, err := CalculatePrebuildHash(params)
	require.NoError(t, err)
	require.Equal(t, before, restored)
}
