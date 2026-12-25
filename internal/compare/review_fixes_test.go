package compare

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceNamesFitAndNeverCollide(t *testing.T) {
	opts := Options{
		Task: "t", Tries: 2, Parallel: 1, Timeout: DefaultTimeout,
		Agents: []Agent{{Name: "abcdefghijklmnopqrst", Command: noop}},
	}
	long, err := New("abcdefghijklmnopqrstuvwxyz1234", opts)
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, cand := range long.Candidates {
		require.NoError(t, workspace.ValidateID(cand.Workspace))
		assert.False(t, seen[cand.Workspace])
		seen[cand.Workspace] = true
	}

	opts.Tries = 1
	opts.Agents = []Agent{{Name: "c", Command: noop}}
	first, err := New("a-b", opts)
	require.NoError(t, err)
	opts.Agents = []Agent{{Name: "b-c", Command: noop}}
	second, err := New("a", opts)
	require.NoError(t, err)
	assert.NotEqual(t, first.Candidates[0].Workspace, second.Candidates[0].Workspace)
}

func TestUncommittedCopyHonoursTheRepositoryExcludes(t *testing.T) {
	f := newFixture(t)
	excluded := filepath.Join(t.TempDir(), "ignore")
	require.NoError(t, os.WriteFile(excluded, []byte("by-config\n"), 0o600))
	runGit(t, f.source, "config", "core.excludesFile", excluded)
	require.NoError(t, os.WriteFile(
		filepath.Join(f.source, ".git", "info", "exclude"), []byte("local-only\n"), 0o600))
	for _, name := range []string{"local-only", "by-config", "new.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(f.source, name), []byte("x\n"), 0o600))
	}
	opts := f.options(Agent{Name: "list", Command: "ls > seen.txt"})
	opts.IncludeUncommitted = true
	c, err := New("excl", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	diff, err := f.runner.Store.Diff(context.Background(), c, state(t, c, "list"), nil)
	require.NoError(t, err)
	assert.Contains(t, diff, "+new.txt")
	assert.NotContains(t, diff, "+local-only")
	assert.NotContains(t, diff, "+by-config")
}

func TestFailureAfterChangesIsNotReportedAsASignInProblem(t *testing.T) {
	f := newFixture(t)
	c, err := New("auth", f.options(Agent{
		Name:      "fixer",
		Command:   "echo 'the page says Not logged in' | tee page.txt\nexit 1",
		LoginText: []string{"Not logged in"},
	}))
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	assert.Equal(t, StateFailed, state(t, c, "fixer").State)
	assert.Equal(t, "the agent exited with status 1", state(t, c, "fixer").Error)
}

func TestSourceWithoutACommitIsRefused(t *testing.T) {
	f := newFixture(t)
	empty := t.TempDir()
	runGit(t, empty, "init", "--quiet")
	require.NotEmpty(t, f.source)

	_, err := ResolveSource(context.Background(), empty)

	assert.ErrorContains(t, err, "no commit")
}

func TestShortenedTextStaysValidUTF8(t *testing.T) {
	line := firstLine(strings.Repeat("é", 80), 71)
	assert.True(t, utf8.ValidString(line))

	tail := &tailWriter{}
	tail.record(true)
	_, err := tail.Write([]byte("x" + strings.Repeat("é", 200)))
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(tail.last()))
}
