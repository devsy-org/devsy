package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDotfilesTargetDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for input, want := range map[string]string{
		"":              filepath.Join(home, "dotfiles"),
		"~/my dotfiles": filepath.Join(home, "my dotfiles"),
		"relative":      filepath.Join(home, "relative"),
		"/custom/path":  "/custom/path",
	} {
		got, err := dotfilesTargetDir("", input)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestRunDotfilesTargetPath(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	run := func(dir string, cmd *exec.Cmd) {
		t.Helper()
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
	}
	repo := initDotfilesRepo(t, root, run, "dotfiles")
	require.NoError(t, os.WriteFile(
		filepath.Join(repo, "install.sh"),
		[]byte("#!/bin/sh\nprintf installed > installed\n"),
		0o600,
	))
	run(repo, exec.Command("git", "add", "install.sh"))
	run(repo, exec.Command("git", "commit", "-m", "add installer"))
	t.Chdir(root)
	target := filepath.Join(root, "custom target")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, RunDotfiles(context.Background(), DotfilesConfig{
		Repository: "file://" + repo,
		TargetPath: target,
	}))
	require.FileExists(t, filepath.Join(target, "installed"))
}

func TestCheckCustomDotfilesTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.ErrorContains(t, checkCustomDotfilesTarget("", home), "home directory")

	other := t.TempDir()
	require.NoError(t, checkCustomDotfilesTarget("", other))
	require.NoError(t, checkCustomDotfilesTarget("", filepath.Join(other, "missing")))

	require.NoError(t, os.WriteFile(filepath.Join(other, ".bashrc"), nil, 0o600))
	require.ErrorContains(t, checkCustomDotfilesTarget("", other), "not a git checkout")

	require.NoError(t, os.Mkdir(filepath.Join(other, ".git"), 0o700))
	require.NoError(t, checkCustomDotfilesTarget("", other))
}

func TestCloneDotfilesSubmodules(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	run := func(dir string, cmd *exec.Cmd) {
		t.Helper()
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
	}

	nested := initDotfilesRepo(t, root, run, "nested")
	sub := initDotfilesRepo(t, root, run, "sub")
	run(sub, exec.Command("git", "submodule", "add", "../nested", "nested"))
	run(sub, exec.Command("git", "commit", "-am", "add nested submodule"))
	repo := initDotfilesRepo(t, root, run, "dotfiles")
	run(repo, exec.Command("git", "submodule", "add", "../sub", "module"))
	run(repo, exec.Command("git", "commit", "-am", "add submodule"))
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = repo
	pinned, err := cmd.Output()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(nested, "file"), []byte("new nested"), 0o600))
	run(nested, exec.Command("git", "commit", "-am", "update nested"))
	run(sub, exec.Command("git", "-C", "nested", "pull"))
	run(sub, exec.Command("git", "commit", "-am", "update nested reference"))
	run(repo, exec.Command("git", "-C", "module", "pull"))
	run(repo, exec.Command("git", "commit", "-am", "update module reference"))
	for _, tc := range []struct {
		name    string
		ref     string
		enabled bool
		want    string
	}{
		{name: "default off", ref: "@sha256:" + strings.TrimSpace(string(pinned))},
		{name: "pinned", ref: "@sha256:" + strings.TrimSpace(string(pinned)), enabled: true, want: "nested"},
		{name: "latest", enabled: true, want: "new nested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "clone")
			require.NoError(
				t,
				cloneDotfiles(context.Background(), "file://"+repo+tc.ref, target, tc.enabled),
			)
			_, err := os.Stat(filepath.Join(target, "module", "file"))
			if tc.enabled {
				require.NoError(t, err)
				path := filepath.Clean(filepath.Join(target, "module", "nested", "file"))
				content, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, tc.want, string(content))
			} else {
				require.True(t, os.IsNotExist(err))
			}
		})
	}
}

func initDotfilesRepo(t *testing.T, root string, run func(string, *exec.Cmd), name string) string {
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
