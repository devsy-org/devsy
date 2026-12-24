package batch

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type localWorkspaces struct {
	mu      sync.Mutex
	dirs    map[string]string
	deleted []string
}

func (w *localWorkspaces) Up(_ context.Context, request UpRequest) error {
	id, dir := request.ID, request.Dir
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dirs[id] = dir
	return os.WriteFile(filepath.Join(dir, "from-setup.txt"), []byte("setup\n"), 0o600)
}

func (w *localWorkspaces) Exec(ctx context.Context, id string, streams Streams) error {
	w.mu.Lock()
	dir := w.dirs[id]
	w.mu.Unlock()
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
	w.deleted = append(w.deleted, id)
	return nil
}

func gitIdentity(t *testing.T) {
	t.Helper()
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Batch Test")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "batch@example.com")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // test input
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func remoteRepo(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	require.NoError(t, os.MkdirAll(source, 0o700))
	runGit(t, source, "init", "--quiet", "--initial-branch=main")
	for file, content := range files {
		path := filepath.Join(source, filepath.FromSlash(file))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	runGit(t, source, "add", "-A")
	runGit(t, source, "commit", "--quiet", "-m", "init")
	bare := filepath.Join(t.TempDir(), name+".git")
	runGit(t, source, "clone", "--quiet", "--bare", ".", bare)
	return bare
}

type fixture struct {
	store      Store
	workspaces *localWorkspaces
	runner     *Runner
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake workspace runs scripts with a POSIX shell")
	}
	gitIdentity(t)
	store := Store{Root: t.TempDir()}
	workspaces := &localWorkspaces{dirs: map[string]string{}}
	return fixture{
		store:      store,
		workspaces: workspaces,
		runner:     &Runner{Store: store, Workspaces: workspaces},
	}
}

func options(script string) Options {
	return Options{Script: script, Parallel: 3, Timeout: time.Minute}
}

const bump = `if [ -f version ]; then echo 2 > version; fi`

func versionRepo(t *testing.T, name string) string {
	t.Helper()
	return remoteRepo(t, name, map[string]string{"version": "1\n"})
}

func TestRunReportsEachRepository(t *testing.T) {
	f := newFixture(t)
	changed := versionRepo(t, "changed")
	untouched := remoteRepo(t, "untouched", map[string]string{"other": "x\n"})
	broken := versionRepo(t, "broken")
	b, err := New("demo", options(bump), []RepoSpec{
		{URL: changed, TestCommand: "echo generated > from-test; grep -q 2 version"},
		{URL: untouched},
		{URL: broken, TestCommand: "exit 1"},
	})
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), b))

	assert.Equal(t, StatusChanged, b.Repos[0].Status)
	assert.Equal(t, StatusUnchanged, b.Repos[1].Status)
	assert.Equal(t, StatusTestsFailed, b.Repos[2].Status)
	assert.Equal(t, 1, b.Failed())
	diff, err := Publisher{Store: f.store}.Diff(context.Background(), b, b.Repos[0])
	require.NoError(t, err)
	assert.Contains(t, diff, "+2")
	assert.NotContains(t, diff, "from-setup.txt")
	assert.NotContains(t, diff, "from-test")
	assert.Equal(t, 1, b.Repos[0].Files)
	for _, repo := range b.Repos {
		assert.Contains(t, f.workspaces.deleted, repo.Workspace)
		assert.NoDirExists(t, f.store.repoPaths(b.Name, repo).checkout)
	}
}

func TestRunResumesOnlyWhatDidNotSucceed(t *testing.T) {
	f := newFixture(t)
	flag := filepath.Join(t.TempDir(), "ready")
	b, err := New("resume", options(bump), []RepoSpec{
		{URL: versionRepo(t, "ok")},
		{URL: versionRepo(t, "flaky"), TestCommand: "test -f " + flag},
	})
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), b))
	require.Equal(t, 1, b.Failed())

	require.NoError(t, os.WriteFile(flag, nil, 0o600))
	loaded, err := f.store.Load("resume")
	require.NoError(t, err)
	var steps []string
	f.runner.Progress = func(repo Repo, _ string) { steps = append(steps, repo.URL) }
	require.NoError(t, f.runner.Run(context.Background(), loaded))

	assert.Zero(t, loaded.Failed())
	assert.NotContains(t, steps, loaded.Repos[0].URL)
}

func TestRunKeepsPassedValuesOutOfTheLogAndTheDiff(t *testing.T) {
	f := newFixture(t)
	t.Setenv("BATCH_TOKEN", "very-secret-value")
	opts := options(`echo "using $BATCH_TOKEN"; echo "$BATCH_TOKEN" > version`)
	opts.PassEnv = []string{"BATCH_TOKEN"}
	b, err := New("secret", opts, []RepoSpec{{URL: versionRepo(t, "leak")}})
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), b))

	repo := b.Repos[0]
	assert.Equal(t, StatusFailed, repo.Status)
	assert.Contains(t, repo.Error, "BATCH_TOKEN")
	assert.NoFileExists(t, f.store.repoPaths(b.Name, repo).patch)
	log, err := os.ReadFile(f.store.LogPath(b.Name, repo))
	require.NoError(t, err)
	assert.NotContains(t, string(log), "very-secret-value")
}

func TestRunStopsAtTheTimeLimit(t *testing.T) {
	f := newFixture(t)
	opts := options("exec sleep 30")
	opts.Timeout = 2 * time.Second
	b, err := New("slow", opts, []RepoSpec{{URL: versionRepo(t, "slow")}})
	require.NoError(t, err)

	require.NoError(t, f.runner.Run(context.Background(), b))

	assert.Equal(t, StatusFailed, b.Repos[0].Status)
	assert.Contains(t, b.Repos[0].Error, "timed out")
}

type fakeForge struct {
	created []NewPullRequest
	state   PullRequestState
	merged  []MergeOptions
}

func (f *fakeForge) Supports(string) bool { return true }

func (f *fakeForge) Find(context.Context, string, string) (string, error) { return "", nil }

func (f *fakeForge) Create(_ context.Context, pr NewPullRequest) (string, error) {
	f.created = append(f.created, pr)
	return "https://example.com/pull/1", nil
}

func (f *fakeForge) View(context.Context, string) (PullRequestState, error) {
	return f.state, nil
}

func (f *fakeForge) Merge(_ context.Context, _ string, opts MergeOptions) error {
	f.merged = append(f.merged, opts)
	return nil
}

func TestPublishPushesTheReviewedTreeAndMergesIt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	remote := versionRepo(t, "publish")
	b, err := New("ship", options(bump), []RepoSpec{{URL: remote}})
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(ctx, b))
	forge := &fakeForge{}
	publisher := Publisher{Store: f.store, Forge: forge}
	repo := b.Repos[0]
	require.True(t, publisher.Publishable(repo, false))

	_, err = publisher.Publish(ctx, b, repo, Proposal{Title: "Bump"})
	require.NoError(t, err)

	assert.Equal(t, repo.Tree, runGit(t, remote, "rev-parse", "devsy/ship^{tree}"))
	assert.Equal(t, "Bump", runGit(t, remote, "log", "-1", "--format=%s", "devsy/ship"))
	require.Len(t, forge.created, 1)
	assert.Equal(t, "main", forge.created[0].Base)
	assert.False(t, publisher.Publishable(repo, false))

	forge.state = PullRequestState{
		State: pullRequestOpen, Mergeable: "MERGEABLE",
		Checks: ChecksPassing, Head: "someone-else",
	}
	followed, err := publisher.Follow(ctx, b)
	require.NoError(t, err)
	require.Error(t, publisher.Merge(ctx, b, followed[0], "squash"))

	forge.state.Head = repo.PullRequest.Head
	followed, err = publisher.Follow(ctx, b)
	require.NoError(t, err)
	require.NoError(t, publisher.Merge(ctx, b, followed[0], "squash"))
	assert.Equal(t, []MergeOptions{{Method: "squash", Head: repo.PullRequest.Head}}, forge.merged)
	assert.Equal(t, StatusMerged, repo.Status)
}

func TestStoreAllowsOneProcessPerBatch(t *testing.T) {
	store := Store{Root: t.TempDir()}
	unlock, err := store.Lock("one")
	require.NoError(t, err)
	_, err = store.Lock("one")
	require.ErrorContains(t, err, "in use")
	unlock()
	_, err = store.Load("one")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = store.Load("../escape")
	require.Error(t, err)
}

func TestRunRefusesAnEscapingConfigUnlessTrusted(t *testing.T) {
	files := map[string]string{
		"version":                         "1\n",
		".devcontainer/devcontainer.json": `{"image":"x","extends":"../../outside.json"}`,
	}
	f := newFixture(t)
	remote := remoteRepo(t, "escaping", files)
	b, err := New("restricted", options(bump), []RepoSpec{{URL: remote}})
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), b))
	assert.Equal(t, StatusFailed, b.Repos[0].Status)

	opts := options(bump)
	opts.Trusted = true
	trusted, err := New("trusted", opts, []RepoSpec{{URL: remote}})
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(context.Background(), trusted))
	assert.Equal(t, StatusChanged, trusted.Repos[0].Status)
}
