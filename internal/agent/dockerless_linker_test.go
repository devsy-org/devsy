//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRefreshLinkerCache(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	ldconfig := filepath.Join(dir, "ldconfig")

	refreshLinkerCache(t.Context(), ldconfig)
	require.NoFileExists(t, marker, "images without ldconfig are left alone")

	script := "#!/bin/sh\ntouch '" + marker + "'\n"
	// #nosec G306 -- the test runs this script
	require.NoError(t, os.WriteFile(ldconfig, []byte(script), 0o700))
	refreshLinkerCache(t.Context(), ldconfig)
	require.FileExists(t, marker)
}
