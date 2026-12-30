package compare

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/batch"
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

func TestChangeLostToAnOutageIsSavedWithoutRunningTheAgentAgain(t *testing.T) {
	f := newFixture(t)
	runs := filepath.Join(t.TempDir(), "runs")
	opts := f.options(Agent{
		Name:    "writer",
		Command: "echo ran >> " + runs + "\necho done > done.txt",
	})
	opts.TestCommand = "test -f done.txt"
	c, err := New("outage", opts)
	require.NoError(t, err)
	state(t, c, writerAgent).Provider = "recovery-provider"
	f.runner.Workspaces = func(provider string) batch.Workspaces {
		assert.Equal(t, "recovery-provider", provider)
		return f.workspaces
	}
	f.runner.Progress = func(_ Candidate, step string) {
		if step == runningAgent {
			f.workspaces.setDownAfterAgent()
		}
	}

	require.NoError(t, f.runner.Run(context.Background(), c))

	cand := state(t, c, writerAgent)
	assert.Equal(t, StateFailed, cand.State)
	assert.True(t, cand.Unsaved)
	assert.True(t, cand.WorkspaceKept)
	assert.Contains(t, cand.Error, "devsy agent compare run outage")
	assert.Equal(t, 1, c.Unkept())
	require.ErrorContains(t,
		f.runner.Store.Keep(context.Background(), c, cand, KeepRequest{}), "not saved")

	require.NoError(t, f.runner.Run(context.Background(), c))
	assert.True(t, state(t, c, writerAgent).Unsaved, "still down")

	f.runner.RetryFailed = true
	require.NoError(t, f.runner.Run(context.Background(), c))
	assert.True(t, state(t, c, writerAgent).Unsaved, "retrying must not discard it while down")

	f.workspaces.setUp()
	f.runner.Progress = nil
	f.runner.RetryFailed = false
	require.NoError(t, f.runner.Run(context.Background(), c))

	cand = state(t, c, writerAgent)
	assert.Equal(t, StateChanged, cand.State, cand.Error)
	assert.False(t, cand.Unsaved)
	assert.False(t, cand.WorkspaceKept)
	assert.Equal(t, 1, cand.Files)
	assert.Equal(t, TestsPassed, cand.Tests)
	ran, err := os.ReadFile(runs) //nolint:gosec // written by this test
	require.NoError(t, err)
	assert.Equal(t, "ran\n", string(ran))
}

func TestStoredSecretsReachTheAgentAndAreNeverSaved(t *testing.T) {
	f := newFixture(t)
	f.runner.Secret = func(name string) (string, error) { return "value-of-" + name, nil }
	opts := f.options(
		Agent{Name: "uses", Command: `test "$RENAMED" = value-of-TOKEN && echo yes > ok.txt`},
		Agent{Name: "leaks", Command: `echo "$RENAMED" > leaked.txt`},
	)
	opts.Secrets = []string{"TOKEN,target=RENAMED", "mounted,type=mount"}
	c, err := New("secrets", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	assert.Equal(t, StateChanged, state(t, c, "uses").State, state(t, c, "uses").Error)
	leaked := state(t, c, "leaks")
	assert.Equal(t, StateFailed, leaked.State)
	assert.Zero(t, leaked.Files)
	assert.Contains(t, leaked.Error, "RENAMED")
}

func TestMissingGitIdentityIsExplainedBeforeAnythingChanges(t *testing.T) {
	f := newFixture(t)
	c, err := New("who", f.options(Agent{Name: writerAgent, Command: "echo a > a.txt"}))
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), c))

	config := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[user]\n\tuseConfigOnly = true\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	for _, name := range []string{
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	runGit(t, f.source, "config", "--local", "core.abbrev", "12")
	branches := runGit(t, f.source, "branch", "--list")

	err = f.runner.Store.Keep(context.Background(), c, state(t, c, writerAgent), KeepRequest{})

	require.ErrorContains(t, err, "git config --global user.name")
	require.ErrorContains(t, err, "git config --global user.email")
	assert.Equal(t, branches, runGit(t, f.source, "branch", "--list"))
	assert.Empty(t, state(t, c, writerAgent).Branch)

	require.NoError(t, os.WriteFile(filepath.Join(f.source, "dirty.txt"), []byte("x\n"), 0o600))
	opts := f.options(Agent{Name: writerAgent, Command: noop})
	opts.IncludeUncommitted = true
	dirty, err := New("who-dirty", opts)
	require.NoError(t, err)
	assert.ErrorContains(t,
		f.runner.Run(context.Background(), dirty), "git config --global user.name")
}
