package devcontainer

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func worktreeGit(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // fixed test arguments
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func newWorktree(t *testing.T) (main, linked string) {
	t.Helper()
	if runtime.GOOS == goosWindows {
		t.Skip("linked worktrees are not mounted on Windows")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	main, linked = filepath.Join(root, "main"), filepath.Join(root, "linked")
	worktreeGit(t, "init", "-q", "-b", "main", main)
	worktreeGit(t, "-C", main, "commit", "-q", "--allow-empty", "-m", "initial")
	worktreeGit(t, "-C", main, "worktree", "add", "-q", "-b", "feature", linked)
	return main, linked
}

func describeMounts(
	t *testing.T,
	folder string,
	access provider.GitWorktreeAccess,
) (targets worktreeTargets, described map[string]string) {
	t.Helper()
	worktree, err := findLinkedWorktree(folder)
	require.NoError(t, err)
	require.NotNil(t, worktree)
	targets, err = worktree.targets("/workspaces/linked")
	require.NoError(t, err)
	mounts, err := worktree.mounts(targets, access)
	require.NoError(t, err)
	described = map[string]string{}
	for _, mount := range mounts {
		described[mount.Target] = "rw"
		if mount.IsReadOnly() {
			described[mount.Target] = "ro"
		}
	}
	return targets, described
}

func TestLinkedWorktreeLimitedMounts(t *testing.T) {
	main, linked := newWorktree(t)
	common := filepath.Join(main, ".git")

	targets, mounts := describeMounts(t, linked, provider.GitWorktreeAccessLimited)

	assert.Equal(t, common, targets.common)
	gitDir := filepath.Join(common, "worktrees", "linked")
	assert.Equal(t, map[string]string{
		common:                                   "ro",
		filepath.Join(common, "objects"):         "rw",
		filepath.Join(common, "refs"):            "rw",
		filepath.Join(common, "logs"):            "rw",
		gitDir:                                   "rw",
		filepath.Join(gitDir, "commondir"):       "ro",
		filepath.Join(gitDir, "gitdir"):          "ro",
		filepath.Join(gitDir, "config.worktree"): "ro",
		filepath.Join(gitDir, "modules"):         "ro",
		"/workspaces/linked/.git":                "ro",
	}, mounts)
}

func TestLinkedWorktreeFullMountsProtectConfigAndHooks(t *testing.T) {
	main, linked := newWorktree(t)
	common := filepath.Join(main, ".git")

	_, mounts := describeMounts(t, linked, provider.GitWorktreeAccessFull)

	assert.Equal(t, "rw", mounts[common])
	assert.Equal(t, "ro", mounts[filepath.Join(common, "config")])
	assert.Equal(t, "ro", mounts[filepath.Join(common, "hooks")])
	assert.Equal(t, "ro", mounts[filepath.Join(common, "worktrees")])
	assert.Equal(t, "rw", mounts[filepath.Join(common, "worktrees", "linked")])
}

func TestLinkedWorktreeRelativePointer(t *testing.T) {
	_, linked := newWorktree(t)
	relative := "gitdir: ../main/.git/worktrees/linked\n"
	require.NoError(t, os.WriteFile(filepath.Join(linked, ".git"), []byte(relative), 0o600))

	targets, _ := describeMounts(t, linked, provider.GitWorktreeAccessLimited)

	assert.Equal(t, "/workspaces/main/.git", targets.common)
}

func TestFindLinkedWorktreeIgnoresOtherFolders(t *testing.T) {
	main, _ := newWorktree(t)
	separate := t.TempDir()
	store := filepath.Join(t.TempDir(), "store")
	worktreeGit(t, "init", "-q", "--separate-git-dir", store, separate)

	for _, folder := range []string{main, separate, t.TempDir()} {
		worktree, err := findLinkedWorktree(folder)
		require.NoError(t, err)
		assert.Nil(t, worktree)
	}
}

func TestFindLinkedWorktreeRefusesForgedPointer(t *testing.T) {
	main, _ := newWorktree(t)
	forged := t.TempDir()
	pointer := "gitdir: " + filepath.Join(main, ".git", "worktrees", "linked") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(forged, ".git"), []byte(pointer), 0o600))

	_, err := findLinkedWorktree(forged)

	assert.ErrorContains(t, err, "belongs to another folder")
}

func TestLinkedWorktreeRefusesPlantedLink(t *testing.T) {
	main, linked := newWorktree(t)
	gitDir := filepath.Join(main, ".git", "worktrees", "linked")
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(gitDir, "modules")))
	worktree, err := findLinkedWorktree(linked)
	require.NoError(t, err)
	targets, err := worktree.targets("/workspaces/linked")
	require.NoError(t, err)

	mounts, err := worktree.mounts(targets, provider.GitWorktreeAccessLimited)

	require.ErrorContains(t, err, "is a link")
	assert.Empty(t, mounts)
}

func TestRemoveGitWorktreePlaceholderLetsGitRemoveTheWorktree(t *testing.T) {
	main, linked := newWorktree(t)
	describeMounts(t, linked, provider.GitWorktreeAccessLimited)

	removeGitWorktreePlaceholder(linked)

	worktreeGit(t, "-C", main, "worktree", "remove", linked)
	assert.NoDirExists(t, linked)
}
