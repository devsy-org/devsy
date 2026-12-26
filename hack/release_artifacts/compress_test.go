package main

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompressBinariesTakesOnlyTheCLI(t *testing.T) {
	dir := t.TempDir()
	cli := []string{"devsy-linux-amd64", "devsy-darwin-arm64-homebrew", "devsy-windows-arm64.exe"}
	other := []string{"devsy-agent-linux-amd64.bin", "Devsy_mac_x64.dmg"}
	for _, name := range append(append([]string{}, cli...), other...) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	}

	require.NoError(t, compressBinaries(dir))

	for _, name := range cli {
		file, err := os.Open(filepath.Join(dir, name+"-compressed.gz"))
		require.NoError(t, err)
		reader, err := gzip.NewReader(file)
		require.NoError(t, err)
		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, file.Close())
		assert.Equal(t, name, string(content))
	}
	for _, name := range other {
		assert.NoFileExists(t, filepath.Join(dir, name+"-compressed.gz"))
	}
}

func TestCompressBinariesFailsWithoutBinaries(t *testing.T) {
	require.Error(t, compressBinaries(t.TempDir()))
}
