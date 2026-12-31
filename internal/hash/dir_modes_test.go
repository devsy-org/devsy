package hash

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/sumdb/dirhash"
)

func TestSelectedFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX permissions")
	}
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	ignored := filepath.Join(root, "ignored")
	for _, file := range []string{first, second, ignored} {
		require.NoError(t, os.WriteFile(file, []byte("same"), 0o600))
	}
	key := func() string {
		t.Helper()
		value, err := DirectoryHash(root, []string{"ignored"}, nil)
		require.NoError(t, err)
		return value
	}

	setMode := func(file string, mode os.FileMode) {
		t.Helper()
		require.NoError(t, os.Chmod(file, mode))
	}
	original := key()
	setMode(ignored, 0o700)
	stamp := time.Unix(1234567890, 0)
	require.NoError(t, os.Chtimes(first, stamp, stamp))
	require.Equal(t, original, key())

	setMode(first, 0o700)
	executable := key()
	require.NotEqual(t, original, executable)
	setMode(first, 0o600)
	setMode(second, 0o700)
	require.NotEqual(t, executable, key())
	setMode(second, 0o640)
	require.NotEqual(t, original, key())
	setMode(second, 0o600)
	require.Equal(t, original, key())
}

func TestNestedLinkInputs(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "selected")
	require.NoError(t, os.Mkdir(selected, 0o750))
	key := func() string {
		t.Helper()
		value, err := DirectoryHash(root, []string{"ignored"}, []string{"selected"})
		require.NoError(t, err)
		return value
	}
	outside := filepath.Join(t.TempDir(), "outside")
	ignored := filepath.Join(root, "ignored")
	require.NoError(t, os.WriteFile(ignored, []byte("original"), 0o600))
	require.NoError(t, os.Symlink("../ignored", filepath.Join(selected, "linked")))
	require.NoError(t, os.Symlink(outside, filepath.Join(selected, "external")))
	before := key()
	require.NoError(t, os.WriteFile(outside, []byte("external"), 0o600))
	require.Equal(t, before, key())
	require.NoError(t, os.WriteFile(ignored, []byte("changed"), 0o600))
	require.NotEqual(t, before, key())
}

func TestTreeOnlyKeys(t *testing.T) {
	root := t.TempDir()
	key := func() string {
		t.Helper()
		value, err := DirectoryHash(root, nil, nil)
		require.NoError(t, err)
		return value
	}
	empty := key()
	entry := filepath.Join(root, "entry")
	require.NoError(t, os.Mkdir(entry, 0o750))
	directory := key()
	require.NotEqual(t, empty, directory)
	require.NoError(t, os.Remove(entry))
	require.NoError(t, os.Symlink("missing", entry))
	dangling := key()
	require.NotEqual(t, directory, dangling)
	require.NoError(t, os.Remove(entry))
	require.NoError(t, os.Symlink("also-missing", entry))
	require.NotEqual(t, dangling, key())
}

func TestRegularFileAvoidsLegacyContentOnlyKey(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "run"), []byte("script"), 0o600))
	legacy, err := dirhash.HashDir(root, "", dirhash.Hash1)
	require.NoError(t, err)
	key, err := DirectoryHash(root, nil, nil)
	require.NoError(t, err)
	require.NotEqual(t, legacy, key)
}
