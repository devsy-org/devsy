package compare

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type localWorkspaces struct {
	mu      sync.Mutex
	dirs    map[string]string
	deleted []string
	ups     int

	slowSnapshots time.Duration
	down          bool
	dropping      bool
}

var (
	errDown          = errors.New("cannot connect to the Docker daemon")
	errTestWorkspace = errors.New("workspace never started on this provider")
)

func (w *localWorkspaces) Up(_ context.Context, request batch.UpRequest) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.down {
		return errDown
	}
	w.ups++
	w.dirs[request.ID] = request.Dir
	return nil
}

func (w *localWorkspaces) Exec(ctx context.Context, id string, streams batch.Streams) error {
	w.mu.Lock()
	dir, down := w.dirs[id], w.down
	if w.dropping && streams.Script != batch.SnapshotScript {
		w.down = true
	}
	w.mu.Unlock()
	if down {
		return errDown
	}
	if dir == "" {
		return errTestWorkspace
	}
	if err := w.delaySnapshot(ctx, streams.Script); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(streams.Script)
	cmd.Stdout, cmd.Stderr = streams.Stdout, streams.Stderr
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func (w *localWorkspaces) Delete(_ context.Context, id string, _ io.Writer) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.down {
		return errDown
	}
	w.deleted = append(w.deleted, id)
	return nil
}

func (w *localWorkspaces) delaySnapshot(ctx context.Context, script string) error {
	if w.slowSnapshots <= 0 || script != batch.SnapshotScript {
		return nil
	}
	select {
	case <-time.After(w.slowSnapshots):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *localWorkspaces) setDownAfterAgent() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dropping = true
}

func (w *localWorkspaces) setUp() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down, w.dropping = false, false
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // test input
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func sourceRepo(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Compare Test")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "compare@example.com")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	source := filepath.Join(t.TempDir(), "source")
	require.NoError(t, os.MkdirAll(source, 0o700))
	runGit(t, source, "init", "--quiet", "--initial-branch=main")
	require.NoError(t, os.WriteFile(filepath.Join(source, "README.md"), []byte("hello\n"), 0o600))
	runGit(t, source, "add", "-A")
	runGit(t, source, "commit", "--quiet", "-m", "init")
	resolved, err := ResolveSource(context.Background(), source)
	require.NoError(t, err)
	return resolved
}

const (
	noop         = "true"
	writerAgent  = "writer"
	runningAgent = "running agent"
)

type fixture struct {
	runner     *Runner
	workspaces *localWorkspaces
	source     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	workspaces := &localWorkspaces{dirs: map[string]string{}}
	return &fixture{
		runner: &Runner{
			Store:      Store{Root: t.TempDir()},
			Workspaces: func(string) batch.Workspaces { return workspaces },
		},
		workspaces: workspaces,
		source:     sourceRepo(t),
	}
}

func (f *fixture) options(agents ...Agent) Options {
	return Options{
		Task: "do the thing", Agents: agents, Tries: 1, Source: f.source,
		Parallel: 2, Timeout: time.Minute, Trusted: true,
	}
}

func state(t *testing.T, c *Comparison, id string) *Candidate {
	t.Helper()
	cand, err := c.Candidate(id)
	require.NoError(t, err)
	return cand
}

func TestRunComparesTriesAndKeepsOneAsBranch(t *testing.T) {
	f := newFixture(t)
	opts := f.options(
		Agent{Name: writerAgent, Command: `echo "try $DEVSY_TRY: $DEVSY_TASK" > out.txt
git add -A && git commit --quiet -m agent`},
	)
	opts.Tries = 3
	opts.TestCommand = `test "$DEVSY_TRY" != 2`
	require.NoError(t, os.WriteFile(filepath.Join(f.source, "README.md"), []byte("mine\n"), 0o600))
	c, err := New("demo", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	assert.Contains(t, c.Warning, "uncommitted changes")
	for _, cand := range c.Candidates {
		assert.Equal(t, StateChanged, cand.State, cand.Error)
		assert.Equal(t, 1, cand.Files)
		assert.False(t, cand.WorkspaceKept)
	}
	assert.Equal(t, TestsPassed, state(t, c, "writer-1").Tests)
	assert.Equal(t, TestsFailed, state(t, c, "writer-2").Tests)
	assert.Len(t, f.workspaces.deleted, 6)
	assert.Zero(t, c.Unfinished())

	diff, err := f.runner.Store.Diff(context.Background(), c, state(t, c, "writer-3"), nil)
	require.NoError(t, err)
	assert.Contains(t, diff, "+try 3: do the thing")
	between, err := f.runner.Store.Diff(
		context.Background(), c, state(t, c, "writer-1"), state(t, c, "writer-3"))
	require.NoError(t, err)
	assert.Contains(t, between, "-try 1: do the thing")

	headBefore := runGit(t, f.source, "rev-parse", "HEAD")
	require.NoError(t, f.runner.Store.Keep(
		context.Background(), c, state(t, c, "writer-3"), KeepRequest{}))
	assert.Equal(t, headBefore, runGit(t, f.source, "rev-parse", "HEAD"))
	assert.Equal(t, "main", runGit(t, f.source, "branch", "--show-current"))
	assert.Equal(t, "M README.md", runGit(t, f.source, "status", "--short"))
	assert.Equal(t, "try 3: do the thing",
		runGit(t, f.source, "show", "compare/demo-writer-3:out.txt"))
	assert.Equal(t, headBefore, runGit(t, f.source, "rev-parse", "compare/demo-writer-3^"))

	err = f.runner.Store.Keep(context.Background(), c, state(t, c, "writer-3"), KeepRequest{})
	assert.ErrorContains(t, err, "already exists")
}

func TestRunIncludesUncommittedWorkWhenAsked(t *testing.T) {
	f := newFixture(t)
	opts := f.options(Agent{Name: "reader", Command: `cat README.md new.txt > seen.txt`})
	opts.IncludeUncommitted = true
	require.NoError(t, os.WriteFile(filepath.Join(f.source, "README.md"), []byte("mine\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.source, "new.txt"), []byte("new\n"), 0o600))
	c, err := New("dirty", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	cand := state(t, c, "reader")
	assert.Equal(t, StateChanged, cand.State, cand.Error)
	assert.Equal(t, 1, cand.Files)
	assert.NotEqual(t, c.Head, c.Base)
	assert.Empty(t, c.Warning)
	assert.Equal(t, "M README.md\n?? new.txt", runGit(t, f.source, "status", "--short"))
	require.NoError(
		t,
		f.runner.Store.Keep(context.Background(), c, cand, KeepRequest{Branch: "kept"}),
	)
	assert.Equal(t, "mine\nnew", runGit(t, f.source, "show", "kept:seen.txt"))
	assert.Equal(t, "M README.md\n?? new.txt", runGit(t, f.source, "status", "--short"))
}

func TestRunReportsFailedWaitingAndUnchangedAgents(t *testing.T) {
	f := newFixture(t)
	opts := f.options(
		Agent{Name: "fail", Command: "echo partial > partial.txt\nexit 1"},
		Agent{
			Name:        "wait",
			Command:     "echo 'which way?'\nread -r answer || exit 3\necho \"$answer\" > answer.txt",
			WaitingExit: 3,
		},
		Agent{Name: "nologin", Command: "exit 4", LoginExit: 4},
		Agent{
			Name:      "notext",
			Command:   "echo 'Not logged in'\nexit 1",
			LoginText: []string{"Not logged in"},
		},
		Agent{Name: "noop", Command: "echo 'should I continue?'"},
	)
	opts.Parallel = 5
	c, err := New("mixed", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	failed := state(t, c, "fail")
	assert.Equal(t, StateFailed, failed.State)
	assert.Equal(t, 1, failed.Files)
	assert.Equal(t, 1, failed.ExitCode)
	waiting := state(t, c, "wait")
	assert.Equal(t, StateWaiting, waiting.State)
	assert.True(t, waiting.WorkspaceKept)
	assert.Equal(t, "which way?", waiting.LastOutput)
	assert.Equal(t, StateNoLogin, state(t, c, "nologin").State)
	assert.Equal(t, StateNoLogin, state(t, c, "notext").State)
	unchanged := state(t, c, "noop")
	assert.Equal(t, StateUnchanged, unchanged.State)
	assert.Equal(t, "should I continue?", unchanged.LastOutput)
	assert.Equal(t, 4, c.Unfinished())
	assert.NotContains(t, f.workspaces.deleted[5:], waiting.Workspace)

	require.NoError(t, f.runner.Answer(context.Background(), c, waiting, "left"))
	assert.Equal(t, StateChanged, waiting.State, waiting.Error)
	assert.False(t, waiting.WorkspaceKept)
	diff, err := f.runner.Store.Diff(context.Background(), c, waiting, nil)
	require.NoError(t, err)
	assert.Contains(t, diff, "+left")

	err = f.runner.Answer(context.Background(), c, unchanged, "yes")
	assert.ErrorContains(t, err, "not waiting")
}

func TestResumeRunsOnlyUnfinishedCandidates(t *testing.T) {
	f := newFixture(t)
	opts := f.options(
		Agent{Name: "ok", Command: "echo ok > ok.txt"},
		Agent{Name: "flaky", Command: "echo flaky > flaky.txt\nexit 1"},
		Agent{Name: "crashed", Command: "echo crashed > crashed.txt"},
	)
	c, err := New("resume", opts)
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), c))
	okTree := state(t, c, "ok").Tree
	state(t, c, "crashed").State = StateRunning
	require.NoError(t, f.runner.Store.Save(c))
	ups := f.workspaces.ups

	loaded, err := f.runner.Store.Load("resume")
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), loaded))
	assert.Equal(t, ups+1, f.workspaces.ups)
	assert.Equal(t, okTree, state(t, loaded, "ok").Tree)
	assert.Equal(t, StateChanged, state(t, loaded, "crashed").State)
	assert.Equal(t, StateFailed, state(t, loaded, "flaky").State)

	f.runner.RetryFailed = true
	require.NoError(t, f.runner.Run(context.Background(), loaded))
	assert.Equal(t, ups+2, f.workspaces.ups)
}

func TestCancelSavesWhatTheAgentChanged(t *testing.T) {
	f := newFixture(t)
	c, err := New("cancel", f.options(
		Agent{Name: "slow", Command: "echo partial > partial.txt\nsleep 30"}))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	f.runner.Progress = func(_ Candidate, step string) {
		if step == runningAgent {
			time.AfterFunc(300*time.Millisecond, cancel)
		}
	}

	err = f.runner.Run(ctx, c)

	require.ErrorIs(t, err, context.Canceled)
	cand := state(t, c, "slow")
	assert.Equal(t, StateCancelled, cand.State)
	assert.Equal(t, 1, cand.Files)
	assert.Zero(t, c.PID)
}

func TestSecretInDiffIsNotSaved(t *testing.T) {
	f := newFixture(t)
	t.Setenv("COMPARE_TEST_TOKEN", "canary-value-123456")
	opts := f.options(Agent{Name: "leak", Command: `echo "$COMPARE_TEST_TOKEN" > leak.txt
echo "token $COMPARE_TEST_TOKEN"`})
	opts.PassEnv = []string{"COMPARE_TEST_TOKEN"}
	c, err := New("leak", opts)
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), c))

	cand := state(t, c, "leak")
	assert.Equal(t, StateFailed, cand.State)
	assert.Contains(t, cand.Error, "contains the value of COMPARE_TEST_TOKEN")
	assert.True(t, cand.WorkspaceKept)
	assert.Empty(t, cand.Tree)
	log, err := os.ReadFile(f.runner.Store.LogPath("leak", cand))
	require.NoError(t, err)
	assert.NotContains(t, string(log), "canary-value-123456")
	assert.NotContains(t, cand.LastOutput, "canary-value-123456")
}

func TestNewRejectsBadInput(t *testing.T) {
	agent := Agent{Name: "a", Command: noop}
	base := Options{Task: "t", Agents: []Agent{agent}, Tries: 1, Parallel: 1, Timeout: time.Second}
	_, err := New("Bad Name", base)
	require.Error(t, err)
	twice := base
	twice.Agents = []Agent{agent, agent}
	_, err = New("x", twice)
	require.ErrorContains(t, err, "listed twice")
	many := base
	many.Agents = []Agent{agent, {Name: "b", Command: noop}, {Name: "c", Command: noop}}
	many.Tries = 8
	_, err = New("x", many)
	require.ErrorContains(t, err, "at most")
	_, err = ParseAgent("nobody")
	require.ErrorContains(t, err, "unknown agent")
	parsed, err := ParseAgent(`mine=./agent.sh "$DEVSY_TASK" --flag=1`)
	require.NoError(t, err)
	assert.Equal(t, `./agent.sh "$DEVSY_TASK" --flag=1`, parsed.Command)
	builtIn, err := ParseAgent("claude")
	require.NoError(t, err)
	assert.Equal(t, []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
		MissingLogin(builtIn, nil))
}

func TestReviewPointsAtRiskyChanges(t *testing.T) {
	f := newFixture(t)
	require.NoError(
		t,
		os.WriteFile(filepath.Join(f.source, "a_test.go"), []byte("package a\n"), 0o600),
	)
	runGit(t, f.source, "add", "-A")
	runGit(t, f.source, "commit", "--quiet", "-m", "tests")
	opts := f.options(Agent{Name: "agent", Command: `echo more >> README.md
if [ "$DEVSY_TRY" = 2 ]; then rm a_test.go; echo x > go.mod; fi`})
	opts.Tries = 2
	c, err := New("review", opts)
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), c))

	reviews, err := f.runner.Store.Review(context.Background(), c)

	require.NoError(t, err)
	require.Len(t, reviews, 2)
	assert.Equal(t, []string{"not tested"}, reviews[0].Watch)
	assert.Equal(t, []string{
		"not tested",
		"removes or rewrites lines in test files",
		"deletes files",
		"changes dependencies",
	}, reviews[1].Watch)
	only := map[string]bool{}
	for _, file := range reviews[1].Files {
		only[file.Path] = file.Only
	}
	assert.Equal(t, map[string]bool{"README.md": false, "a_test.go": true, "go.mod": true}, only)
}

func TestCancelWhileSavingStillSavesTheChange(t *testing.T) {
	f := newFixture(t)
	c, err := New("late", f.options(Agent{Name: "quick", Command: "echo done > done.txt"}))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	f.runner.Progress = func(_ Candidate, step string) {
		if step == runningAgent {
			time.AfterFunc(150*time.Millisecond, cancel)
		}
	}
	f.workspaces.slowSnapshots = 400 * time.Millisecond

	_ = f.runner.Run(ctx, c)

	cand := state(t, c, "quick")
	assert.Equal(t, 1, cand.Files, cand.Error)
	assert.NotEqual(t, StateFailed, cand.State, cand.Error)

	moved := f.source + "-moved"
	require.NoError(t, os.Rename(f.source, moved))
	err = f.runner.Store.Keep(context.Background(), c, cand, KeepRequest{})
	assert.ErrorContains(t, err, "no longer there")
}
