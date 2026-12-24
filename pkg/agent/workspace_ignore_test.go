package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const windowsOS = "windows"

func writeIgnoreFixture(t *testing.T, lines ...string) (workspaceDir, outside string) {
	t.Helper()
	base := t.TempDir()
	workspaceDir = filepath.Join(base, "a", "b", "workspace")
	outside = filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(workspaceDir, "dist", "nested"), 0o750))
	require.NoError(t, os.MkdirAll(outside, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "main.go"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(workspaceDir, config.IgnoreFileName),
		[]byte(strings.Join(lines, "\n")+"\n"),
		0o600,
	))
	return workspaceDir, outside
}

func TestApplyDevsyIgnoreRemovesPathsInsideTheRepository(t *testing.T) {
	workspaceDir, _ := writeIgnoreFixture(t, "dist", "# comment", "missing")

	require.NoError(t, applyDevsyIgnore(workspaceDir))

	assert.NoDirExists(t, filepath.Join(workspaceDir, "dist"))
	assert.FileExists(t, filepath.Join(workspaceDir, "main.go"))
}

func TestApplyDevsyIgnoreKeepsPathsOutsideTheRepository(t *testing.T) {
	base := filepath.Join("..", "..", "..", "outside")
	workspaceDir, outside := writeIgnoreFixture(t,
		base,
		"dist/../../../../outside",
		"..",
		".",
		"dist",
	)
	absolute := outside
	require.NoError(t, os.WriteFile(
		filepath.Join(workspaceDir, config.IgnoreFileName),
		[]byte(base+"\n"+absolute+"\n..\n.\ndist\n"),
		0o600,
	))

	require.NoError(t, applyDevsyIgnore(workspaceDir))

	assert.FileExists(t, filepath.Join(outside, "keep.txt"))
	assert.FileExists(t, filepath.Join(workspaceDir, "main.go"))
	assert.NoDirExists(t, filepath.Join(workspaceDir, "dist"))
}

func TestApplyDevsyIgnoreDoesNotFollowLinksOutOfTheRepository(t *testing.T) {
	if runtime.GOOS == windowsOS {
		t.Skip("creating symlinks needs extra rights on Windows")
	}
	workspaceDir, outside := writeIgnoreFixture(t, "link/keep.txt", "link/.", "dist/out/keep.txt")
	require.NoError(t, os.Symlink(outside, filepath.Join(workspaceDir, "link")))
	require.NoError(t, os.Symlink(outside, filepath.Join(workspaceDir, "dist", "out")))

	require.NoError(t, applyDevsyIgnore(workspaceDir))

	assert.FileExists(t, filepath.Join(outside, "keep.txt"))
}

func TestApplyDevsyIgnoreRemovesALinkItselfNotItsTarget(t *testing.T) {
	if runtime.GOOS == windowsOS {
		t.Skip("creating symlinks needs extra rights on Windows")
	}
	workspaceDir, outside := writeIgnoreFixture(t, "link")
	require.NoError(t, os.Symlink(outside, filepath.Join(workspaceDir, "link")))

	require.NoError(t, applyDevsyIgnore(workspaceDir))

	_, err := os.Lstat(filepath.Join(workspaceDir, "link"))
	assert.True(t, os.IsNotExist(err))
	assert.FileExists(t, filepath.Join(outside, "keep.txt"))
}

func TestApplyDevsyIgnoreDoesNotReadAnIgnoreFileLinkedFromOutside(t *testing.T) {
	if runtime.GOOS == windowsOS {
		t.Skip("creating symlinks needs extra rights on Windows")
	}
	workspaceDir, outside := writeIgnoreFixture(t, "unused")
	list := filepath.Join(outside, "list")
	require.NoError(t, os.WriteFile(list, []byte("dist\n"), 0o600))
	ignorePath := filepath.Join(workspaceDir, config.IgnoreFileName)
	require.NoError(t, os.Remove(ignorePath))
	require.NoError(t, os.Symlink(list, ignorePath))

	require.NoError(t, applyDevsyIgnore(workspaceDir))

	assert.DirExists(t, filepath.Join(workspaceDir, "dist"))
}
