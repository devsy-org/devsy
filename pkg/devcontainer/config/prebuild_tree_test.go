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

func TestPrebuildHashLinkedWildcardInputs(t *testing.T) {
	for _, source := range []string{"current/*.json", "curr*", "cur[r]ent"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			writeProjectFile(t, root, "packages/v1/app.json", "first")
			writeProjectFile(t, root, ".dockerignore", "packages/v1/ignored.json\n")
			require.NoError(t, os.Symlink("packages/v1", filepath.Join(root, "current")))
			key := func() string {
				t.Helper()
				return prebuildProjectHash(t, root, filepath.Join(root, "Dockerfile"),
					"FROM alpine\nCOPY "+source+" /app/")
			}
			before := key()
			writeProjectFile(t, root, "packages/v1/ignored.json", "ignored")
			writeProjectFile(t, root, "packages/v2/app.json", "other")
			if source == "current/*.json" {
				writeProjectFile(t, root, "packages/v1/notes.txt", "unrelated")
			}
			require.Equal(t, before, key())
			writeProjectFile(t, root, "packages/v1/app.json", "second")
			require.NotEqual(t, before, key())
		})
	}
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
