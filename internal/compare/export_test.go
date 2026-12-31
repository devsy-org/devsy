package compare

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExportRecreatesBinaryAndDeletedFiles(t *testing.T) {
	f := newFixture(t)
	c, err := New("portable", f.options(Agent{
		Name: writerAgent, Command: `rm README.md; printf '\000\001\377\n' > 'two words.bin'`,
	}))
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(t.Context(), c))
	cand := state(t, c, writerAgent)
	out := filepath.Join(t.TempDir(), "agent changes.patch")
	patch, err := f.runner.Store.Export(t.Context(), c, cand, out)
	require.NoError(t, err)
	require.Equal(t, c.Base, patch.Base)
	require.Empty(t, cand.Branch)
	require.Empty(t, runGit(t, f.source, "status", "--porcelain"))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(out)
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0o077)
	}
	copyDir := t.TempDir()
	runGit(t, copyDir, "clone", "--quiet", f.source, ".")
	runGit(t, copyDir, "apply", "--index", out)
	require.Equal(t, cand.Tree, runGit(t, copyDir, "write-tree"))
	require.NoFileExists(t, filepath.Join(copyDir, "README.md"))
	contents, err := fs.ReadFile(os.DirFS(copyDir), "two words.bin")
	require.NoError(t, err)
	require.Equal(t, []byte{0, 1, 255, '\n'}, contents)
}

func TestExportIgnoresLocalDiffPresentation(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.source, "README.md")
	require.NoError(t, os.WriteFile(path, []byte("start\nold\nend\n"), 0o600))
	runGit(t, f.source, "commit", "-qam", "add context")
	c, err := New(
		"context",
		f.options(Agent{Name: writerAgent, Command: `printf 'start\nnew\nend\n' > README.md`}),
	)
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(t.Context(), c))
	cand := state(t, c, writerAgent)
	bare := f.runner.Store.source(c.Name)
	runGit(t, bare, "config", "diff.context", "0")
	runGit(t, bare, "config", "diff.submodule", "log")
	dir := t.TempDir()
	patch, err := f.runner.Store.Export(t.Context(), c, cand, filepath.Join(dir, "change.patch"))
	require.NoError(t, err)
	data, err := fs.ReadFile(os.DirFS(dir), "change.patch")
	require.NoError(t, err)
	require.Contains(t, string(data), " start\n-old\n+new\n end")
	runGit(t, f.source, "apply", "--index", patch.Path)
	require.Equal(t, cand.Tree, runGit(t, f.source, "write-tree"))
}

func TestExportRefusesOverwriteAndCleansUpFailures(t *testing.T) {
	f := newFixture(t)
	c, err := New("portable", f.options(Agent{Name: writerAgent, Command: "echo update > file"}))
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(t.Context(), c))
	cand := state(t, c, writerAgent)
	dir := t.TempDir()
	out := filepath.Join(dir, "already.patch")
	require.NoError(t, os.WriteFile(out, []byte("original"), 0o600))
	_, err = f.runner.Store.Export(t.Context(), c, cand, out)
	require.ErrorIs(t, err, os.ErrExist)
	original, err := fs.ReadFile(os.DirFS(dir), "already.patch")
	require.NoError(t, err)
	require.Equal(t, "original", string(original))
	newFile := filepath.Join(dir, "new.patch")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.runner.Store.Export(ctx, c, cand, newFile)
	require.ErrorIs(t, err, context.Canceled)
	cand.Unsaved = true
	_, err = f.runner.Store.Export(t.Context(), c, cand, newFile)
	require.ErrorContains(t, err, "not saved")
	cand.Unsaved = false
	cand.Tree = strings.Repeat("a", 40)
	_, err = f.runner.Store.Export(t.Context(), c, cand, newFile)
	require.Error(t, err)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "already.patch", entries[0].Name())
}
