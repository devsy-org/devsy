package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepairSSHConfigsCleansTheDefaultConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvHome, filepath.Join(home, "devsy"))
	path := filepath.Join(home, ".ssh", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("# Devsy Start ws.devsy\nHost ws.devsy\n"+
		"  ProxyCommand \"devsy\" workspace ssh --stdio --context default --user vscode ws "+
		"--workdir \"/w/$(id)\"\n  User vscode\n# Devsy End ws.devsy\n"), 0o600))

	repairSSHConfigs()

	out, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	assert.NotContains(t, string(out), "--workdir")
	assert.Contains(t, string(out), "--user vscode ws")
}
