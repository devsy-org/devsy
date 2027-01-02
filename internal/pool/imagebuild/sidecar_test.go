package imagebuild

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArchiveContextMakesTheBinaryExecutable(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "devsy"), []byte("binary"), 0o600))
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch"), 0o600),
	)

	archive, err := archiveContext(dir)
	require.NoError(t, err)

	modes := map[string]int64{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		modes[header.Name] = header.Mode
	}
	assert.Equal(t, map[string]int64{"devsy": 0o755, "Dockerfile": 0o644}, modes)
}
