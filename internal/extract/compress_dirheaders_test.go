//go:build !windows

package extract

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArchiveWithDirectoryHeadersRestoresModesOfFilledDirectories(t *testing.T) {
	source := t.TempDir()
	private := filepath.Join(source, "private")
	require.NoError(t, os.Mkdir(private, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(private, "key"), []byte("k"), 0o600))
	var buf bytes.Buffer
	require.NoError(t, WriteTarWithOptions(&buf, source, TarOptions{DirectoryHeaders: true}))
	dest := t.TempDir()

	require.NoError(t, Extract(&buf, dest, PreserveHeaderOwnership()))

	restored, err := os.Stat(filepath.Join(dest, "private"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), restored.Mode().Perm())
	assert.FileExists(t, filepath.Join(dest, "private", "key"))
}
