package batch

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostGitIgnoresAmbientRepositoryVariables(t *testing.T) {
	wanted, ambient := t.TempDir(), t.TempDir()
	for _, dir := range []string{wanted, ambient} {
		require.NoError(t, Git(t.Context(), GitCall{Dir: dir}, "init", "--quiet"))
	}
	t.Setenv("GIT_DIR", ambient+"/.git")
	got, err := GitOutput(t.Context(), GitCall{Dir: wanted}, "rev-parse", "--absolute-git-dir")
	require.NoError(t, err)
	require.Contains(t, got, wanted)
}
