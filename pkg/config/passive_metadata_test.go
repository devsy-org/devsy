package config

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/internal/dependencytest"
	"github.com/stretchr/testify/require"
)

func TestPassiveMetadataBounds(t *testing.T) {
	root := passiveTestRoot(t)
	file := filepath.Join(root, "metadata")
	const limit = 32
	expected := bytes.Repeat([]byte("x"), limit)
	require.NoError(t, os.WriteFile(file, expected, 0o600))
	dependencytest.Preserve(t, root)

	data, err := ReadPassiveMetadata(file, limit)
	require.NoError(t, err)
	require.Equal(t, expected, data)
	data, err = ReadPassiveMetadata(file, limit-1)
	require.ErrorIs(t, err, errPassiveMetadata)
	require.Empty(t, data)
	_, err = ReadPassiveMetadata(file, maxPassiveMetadata+1)
	require.ErrorIs(t, err, errPassiveMetadata)

	reader := bytes.NewReader(bytes.Repeat([]byte("x"), limit*2))
	data, err = readPassiveBytes(reader, limit)
	require.ErrorIs(t, err, errPassiveMetadata)
	require.Len(t, data, 0)
	require.Equal(t, limit-1, reader.Len())
}

func TestPassiveMetadataRefusesNonregularOrMissing(t *testing.T) {
	root := passiveTestRoot(t)
	dependencytest.Preserve(t, root)
	_, err := ReadPassiveMetadata(root, 32)
	require.ErrorIs(t, err, errPassiveMetadata)
	_, err = ReadPassiveMetadata(filepath.Join(root, "absent"), 32)
	require.ErrorIs(t, err, fs.ErrNotExist)
	sep := string(filepath.Separator)
	_, err = ReadPassiveMetadata(root+sep+".."+sep+"absent", 32)
	require.ErrorIs(t, err, errPassiveMetadata)
}

func TestPassiveMetadataRefusesLinks(t *testing.T) {
	root := passiveTestRoot(t)
	dataDir := filepath.Join(root, "saved")
	require.NoError(t, os.Mkdir(dataDir, 0o700))
	file := filepath.Join(dataDir, "metadata")
	require.NoError(t, os.WriteFile(file, []byte("local fixture"), 0o600))
	fileLink, dirLink := filepath.Join(root, "file-link"), filepath.Join(root, "dir-link")
	if err := os.Symlink(file, fileLink); err != nil && runtime.GOOS == "windows" {
		t.Skip("symlinks require Windows developer mode or privilege")
	} else {
		require.NoError(t, err)
	}
	require.NoError(t, os.Symlink(dataDir, dirLink))
	dependencytest.Preserve(t, root)

	for _, path := range []string{fileLink, filepath.Join(dirLink, "metadata")} {
		_, err := ReadPassiveMetadata(path, 32)
		require.ErrorIs(t, err, errPassiveMetadata)
	}
}

func TestPassiveMetadataRefusesHardLinks(t *testing.T) {
	root := passiveTestRoot(t)
	file, link := filepath.Join(root, "metadata"), filepath.Join(root, "linked")
	require.NoError(t, os.WriteFile(file, []byte("local fixture"), 0o600))
	require.NoError(t, os.Link(file, link))
	dependencytest.Preserve(t, root)
	_, err := ReadPassiveMetadata(link, 32)
	require.ErrorIs(t, err, errPassiveMetadata)
}

func passiveTestRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return root
}
