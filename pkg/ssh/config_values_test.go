package ssh

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const valuesTestWorkspace = "values"

func writeValuesConfig(t *testing.T, user, workdir string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	err := ConfigureSSHConfig(SSHConfigParams{
		SSHConfigPath: path,
		Context:       "default",
		Workspace:     valuesTestWorkspace,
		User:          user,
		Workdir:       workdir,
	})
	if err != nil {
		return "", err
	}
	out, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	return string(out), nil
}

func TestConfigureSSHConfigLeavesOutUnsafeWorkdir(t *testing.T) {
	for _, workdir := range []string{
		"/workspaces/$(id)",
		"/workspaces/`id`",
		"/workspaces/a\"; id; \"",
		"/workspaces/a\nHost *\n  ProxyCommand id",
		"/workspaces/a\rb",
		"/workspaces/%h",
		`/workspaces/a\`,
	} {
		out, err := writeValuesConfig(t, "vscode", workdir)
		require.NoError(t, err, workdir)
		assert.NotContains(t, out, "--workdir", workdir)
		assert.NotContains(t, out, "Host *", workdir)
	}
}

func TestConfigureSSHConfigKeepsOrdinaryWorkdir(t *testing.T) {
	for _, workdir := range []string{"/workspaces/app", "/work/My Project (v2)", "/srv/équipe"} {
		out, err := writeValuesConfig(t, "vscode", workdir)
		require.NoError(t, err, workdir)
		assert.Contains(t, out, `--workdir "`+workdir+`"`)
	}
}

func TestConfigureSSHConfigRefusesUnsafeUser(t *testing.T) {
	for _, user := range []string{
		"a;id", "a id", "$(id)", "a`id`", "a\nProxyCommand id", "-oProxyCommand=id", "a|id", "a&id",
	} {
		_, err := writeValuesConfig(t, user, "")
		assert.Error(t, err, user)
	}
}

func TestConfigureSSHConfigAcceptsOrdinaryUser(t *testing.T) {
	for _, user := range []string{"root", "vscode", "node.js", "a-b_c", "1000", "1000:1000", "me@corp"} {
		out, err := writeValuesConfig(t, user, "")
		require.NoError(t, err, user)
		assert.Contains(t, out, "User "+user)
	}
}
