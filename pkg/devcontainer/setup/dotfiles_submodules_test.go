package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCloneDotfilesSubmodules(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	run := func(dir string, cmd *exec.Cmd) {
		t.Helper()
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
	}
	initRepo := func(name string) string {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.Mkdir(dir, 0o750))
		run(dir, exec.Command("git", "init"))
		run(dir, exec.Command("git", "config", "commit.gpgsign", "false"))
		run(dir, exec.Command("git", "config", "user.name", "Test"))
		run(dir, exec.Command("git", "config", "user.email", "test@example.invalid"))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), []byte(name), 0o600))
		run(dir, exec.Command("git", "add", "file"))
		run(dir, exec.Command("git", "commit", "-m", "initial"))
		return dir
	}
	initRepo("sub")
	repo := initRepo("dotfiles")
	run(repo, exec.Command("git", "submodule", "add", "../sub", "module"))
	run(repo, exec.Command("git", "commit", "-am", "add submodule"))
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "default off", true: "enabled"}[enabled], func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "clone")
			require.NoError(t, cloneDotfiles(context.Background(), "file://"+repo, target, enabled))
			_, err := os.Stat(filepath.Join(target, "module", "file"))
			if enabled {
				require.NoError(t, err)
			} else {
				require.True(t, os.IsNotExist(err))
			}
		})
	}
}
