//go:build !windows

package extract

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractPreservingOwnershipKeepsDirectoryModes(t *testing.T) {
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	for name, mode := range map[string]int64{"private": 0o700, "shared": 0o2775} {
		require.NoError(t, writer.WriteHeader(&tar.Header{
			Name: name + "/", Typeflag: tar.TypeDir, Mode: mode,
			Uid: os.Getuid(), Gid: os.Getgid(),
		}))
	}
	require.NoError(t, writer.Close())
	dest := t.TempDir()

	require.NoError(t, Extract(&buf, dest, PreserveHeaderOwnership()))

	private, err := os.Stat(filepath.Join(dest, "private"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), private.Mode().Perm())
	shared, err := os.Stat(filepath.Join(dest, "shared"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o775), shared.Mode().Perm())
	assert.NotZero(t, shared.Mode()&os.ModeSetgid)
}
