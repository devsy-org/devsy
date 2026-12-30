//go:build !windows

package gitsshsigning

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHelperScriptInstallsAndRunsWithoutBash(t *testing.T) {
	bin := t.TempDir()
	for _, tool := range []string{"sh", chmodTool} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(bin, tool)))
	}
	//nolint:gosec // executable fixture replacing the agent binary
	require.NoError(t, os.WriteFile(
		filepath.Join(bin, "devsy"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700,
	))
	t.Setenv("PATH", bin)
	script := filepath.Join(t.TempDir(), "devsy-ssh-signature")

	require.NoError(t, createHelperScript(0, script))

	//nolint:gosec // script is installed by the test
	out, err := exec.CommandContext(t.Context(), script, "-Y", "sign", "git buffer").Output()
	require.NoError(t, err)
	assert.Equal(t, "internal\nagent\ngit-ssh-signature\n-Y\nsign\ngit buffer\n", string(out))
}
