package feature

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

const (
	stageEnvName     = "devcontainer-features.env"
	stageWrapperName = "devcontainer-features-install.sh"
	stageOutsideData = "outside"
)

// symlinkFeatureFolder returns a feature folder whose generated-file names are
// symlinks to files outside it.
func symlinkFeatureFolder(t *testing.T) (folder string, outsideEnv, outsideWrapper string) {
	t.Helper()
	root := t.TempDir()
	folder = filepath.Join(root, "feature")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	outsideEnv = filepath.Join(root, "outside-env")
	outsideWrapper = filepath.Join(root, "outside-wrapper")
	require.NoError(t, os.WriteFile(outsideEnv, []byte(stageOutsideData), 0o600))
	require.NoError(t, os.WriteFile(outsideWrapper, []byte(stageOutsideData), 0o600))
	if err := os.Symlink(outsideEnv, filepath.Join(folder, stageEnvName)); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	require.NoError(t, os.Symlink(outsideWrapper, filepath.Join(folder, stageWrapperName)))
	return folder, outsideEnv, outsideWrapper
}

func requireStagedRegular(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular(), "%s must be a regular file", path)
}

func requireUntouched(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	require.Equal(t, stageOutsideData, string(data))
}

func TestCopyFeaturesToDestinationDoesNotWriteThroughSymlinks(t *testing.T) {
	folder, outsideEnv, outsideWrapper := symlinkFeatureFolder(t)
	target := filepath.Join(t.TempDir(), "features")

	err := copyFeaturesToDestination([]*config.FeatureSet{{
		ConfigID: "test",
		Folder:   folder,
		Config:   &config.FeatureConfig{},
	}}, target)
	require.NoError(t, err)

	requireUntouched(t, outsideEnv)
	requireUntouched(t, outsideWrapper)
	requireStagedRegular(t, filepath.Join(target, "0", stageEnvName))
	requireStagedRegular(t, filepath.Join(target, "0", stageWrapperName))
}

func TestWriteStagedFileReplacesSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte(stageOutsideData), 0o600))
	path := filepath.Join(dir, "file")
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	require.NoError(t, WriteStagedFile(path, []byte("new"), 0o600))

	requireUntouched(t, outside)
	requireStagedRegular(t, path)
	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
}

func TestWriteStagedFileReplacesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(dir, "file")
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	require.NoError(t, WriteStagedFile(path, []byte("new"), 0o600))

	_, err := os.Lstat(outside)
	require.ErrorIs(t, err, os.ErrNotExist)
	requireStagedRegular(t, path)
}

func TestWriteStagedFileRefusesDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.Mkdir(path, 0o750))

	require.Error(t, WriteStagedFile(path, []byte("new"), 0o600))
}
