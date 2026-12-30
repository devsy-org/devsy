package goal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestForkCopiesOnlyThePinnedWorkspaceCommit(t *testing.T) {
	f, _ := newSourceFixture(t)
	source := filepath.Join(f.root, "seed")
	folder := filepath.Join(f.root, "new workspace")
	w := WorkspaceAccess{Exec: localWorkspace(t, source)}
	commit := f.git(source, "rev-parse", "HEAD")
	f.write(filepath.Join(source, "base.txt"), "unsaved")
	f.write(filepath.Join(source, "untracked"), "leave behind")
	for _, bad := range []string{"", strings.Repeat("b", 41), strings.Repeat("b", 40)} {
		require.Error(t, w.Fork(t.Context(), sourceWorkspaceID, folder, bad))
		require.NoDirExists(t, folder)
	}
	require.NoError(t, w.Fork(t.Context(), sourceWorkspaceID, folder, commit))
	require.Equal(t, commit, f.git(folder, "rev-parse", "HEAD"))
	require.Empty(t, f.git(folder, "remote"))
	require.Equal(t, "first base\n", f.read(filepath.Join(folder, "base.txt")))
	require.NoFileExists(t, filepath.Join(folder, "untracked"))
	f.write(filepath.Join(folder, "base.txt"), "independent")
	require.ErrorIs(t, w.Fork(t.Context(), sourceWorkspaceID, folder, commit), os.ErrExist)
	require.Equal(t, "independent", f.read(filepath.Join(folder, "base.txt")))
	require.Equal(t, "unsaved", f.read(filepath.Join(source, "base.txt")))
}
