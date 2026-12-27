package goal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	remoteID          = "remote-test"
	defaultBranch     = "main"
	sourceWorkspaceID = "test-workspace"
)

func fileAddress(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func newSourceFixture(t *testing.T) (*fixture, Task) {
	t.Helper()
	browser, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("DEVSY_BROWSER", browser)
	root := t.TempDir()
	f := &fixture{
		t:      t,
		root:   root,
		source: filepath.Join(root, "origin.git"),
		state:  filepath.Join(root, "state"),
	}
	seed := filepath.Join(root, "seed")
	f.git(root, "init", "-q", "-b", defaultBranch, seed)
	require.NoError(t, os.Mkdir(filepath.Join(seed, ".devsy"), 0o750))
	require.NoError(t, os.Mkdir(filepath.Join(seed, "docs"), 0o750))
	f.write(filepath.Join(seed, contractFile), `{"test":"test -f base.txt"}`)
	f.write(filepath.Join(seed, "base.txt"), "first base\n")
	f.write(filepath.Join(seed, "docs", "guide.txt"), "old guide\n")
	f.commit(seed, "seed")
	f.git(root, "clone", "-q", "--bare", seed, f.source)
	return f, Task{
		ID: remoteID, Goal: "Write the checked base into the result", Source: fileAddress(f.source),
		Agent: "cat base.txt > result.txt", AgentName: standIn, MaxAttempts: 1,
		Checks:    []Check{{Name: "result-created", Run: "test -s result.txt", Stage: StageTest}},
		Workspace: &WorkspaceSpec{Devsy: f.script("devsy-standin.sh")},
	}
}

func TestGitAddressRefreshesTheBaseAndImportsWithoutOverwriting(t *testing.T) {
	f, task := newSourceFixture(t)
	clone := filepath.Join(f.root, "clone with spaces")
	f.git(f.root, "clone", "-q", f.source, clone)
	t.Chdir(clone)
	first := f.run(task, nil)
	wantOutcome(t, first, OutcomeDelivered)
	require.Equal(t, first.Commit, f.git(clone, "rev-parse", first.Branch))
	require.Empty(t, f.git(f.source, "branch", "--list", first.Branch))

	f.change("new base", func(dir string) { f.write(filepath.Join(dir, "base.txt"), "new base\n") })
	second := f.run(task, nil)
	wantOutcome(t, second, OutcomeDelivered)
	assert.Equal(t, f.main(), second.BaseCommit)
	assert.Equal(t, first.Repository, second.Repository)
	assert.Equal(t, "new base", f.git(second.Repository, "show", second.Branch+":result.txt"))
	assert.Equal(t, first.Commit, f.git(clone, "rev-parse", second.Branch))
	assert.Contains(t, second.MergeCommand, "--source "+quote(second.Repository))
	assert.Contains(t, second.MergeCommand, "--from "+quote(second.BaseCommit))

	f.git(f.source, "update-ref", "-d", "refs/heads/main")
	_, err := Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "no default branch")
}

func TestGitAddressSelectsBranchCommitAndSubfolder(t *testing.T) {
	f, task := newSourceFixture(t)
	first := f.main()
	f.git(f.source, "branch", "alternate", first)
	f.change("new base", func(dir string) { f.write(filepath.Join(dir, "base.txt"), "new base\n") })
	task.Source += "@alternate@subpath:docs"
	task.Agent = "echo new guide > guide.txt"
	task.Checks[0].Run = "grep -qx 'new guide' docs/guide.txt"
	branch := f.run(task, nil)
	wantOutcome(t, branch, OutcomeDelivered)
	assert.Equal(t, first, branch.BaseCommit)
	assert.Equal(t, "new guide", f.git(branch.Repository, "show", branch.Commit+":docs/guide.txt"))

	task.Source = fileAddress(f.source) + "@sha256:" + first
	task.Agent = "echo new guide > docs/guide.txt"
	pinned := f.run(task, nil)
	wantOutcome(t, pinned, OutcomeDelivered)
	assert.Equal(t, first, pinned.BaseCommit)

	task.Source = fileAddress(f.source) + "@alternate"
	task.Base = defaultBranch
	assert.Equal(t, f.main(), f.run(task, nil).BaseCommit)

	task.Base = ""
	task.Source = fileAddress(f.source) + "@alternate@subpath:docs"
	task.Agent = "echo new guide > guide.txt; echo unrelated > ../other.txt"
	outside := f.run(task, nil)
	wantOutcome(t, outside, OutcomeRejected)
	assert.Contains(t, outside.Reason, "other.txt")
}

func TestWorkspaceSourceUsesDetachedHeadAndIgnoresDirtyFiles(t *testing.T) {
	f, task := newSourceFixture(t)
	gitRun := f.run(task, nil)
	workspace := filepath.Join(f.root, "workspace")
	f.git(f.root, "clone", "-q", task.Source, workspace)
	f.git(workspace, "checkout", "-q", "--detach")
	f.write(filepath.Join(workspace, "base.txt"), "workspace commit\n")
	f.commit(workspace, "workspace-only commit")
	head := f.git(workspace, "rev-parse", "HEAD")
	f.write(filepath.Join(workspace, "base.txt"), "dirty file\n")
	f.write(filepath.Join(workspace, "untracked.txt"), "dirty file\n")
	var progress bytes.Buffer
	task.ID, task.Source = "by-workspace", sourceWorkspaceID
	task.Agent = "test ! -e untracked.txt && cat base.txt > result.txt"
	record, err := Run(t.Context(), task, Options{
		StateDir: f.state, Progress: &progress,
		SourceWorkspace: WorkspaceAccess{Exec: localWorkspace(t, workspace)},
	})
	require.NoError(t, err)
	wantOutcome(t, record, OutcomeDelivered)
	assert.Equal(t, head, record.BaseCommit)
	assert.Equal(t, gitRun.Repository, record.Repository)
	assert.Equal(
		t,
		"workspace commit",
		f.git(record.Repository, "show", record.Commit+":result.txt"),
	)
	assert.Contains(t, progress.String(), "Uncommitted changes are not included")
	assert.Equal(t, "dirty file", strings.TrimSpace(f.read(filepath.Join(workspace, "base.txt"))))
}

func localWorkspace(t *testing.T, dir string) func(context.Context, string, batch.Streams) error {
	t.Helper()
	return func(ctx context.Context, name string, streams batch.Streams) error {
		assert.Equal(t, sourceWorkspaceID, name)
		cmd := exec.CommandContext(ctx, "sh", "-s")
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, streams.Stdout, streams.Stderr
		cmd.Stdin = strings.NewReader(streams.Script)
		return cmd.Run()
	}
}

func TestSourceRefusals(t *testing.T) {
	f, task := newSourceFixture(t)
	unsafe := []string{
		"-oProxyCommand=x",
		"git:-x",
		"ext::echo x",
		"git:ext::x",
		"fd::1",
		"ftp://host/repo",
	}
	for _, source := range unsafe {
		task.Source = source
		_, err := Run(t.Context(), task, Options{StateDir: f.state})
		require.Error(t, err, source)
	}
	task.Source = sourceWorkspaceID
	task.Deliver = DeliverMerge
	_, err := Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "not supported for a workspace source")
	task.Deliver, task.Base = DeliverBranch, defaultBranch
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "omit --base")
	task.Deliver, task.Base = DeliverMerge, ""
	task.Source = fileAddress(f.source) + "@sha256:" + f.main()
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "needs a Git branch")
	task.Source = fileAddress(f.source)
	task.ReleaseUnasked = true
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "requires --answer release")
}

func TestGitAddressCredentialsAreUsedWithoutBeingStored(t *testing.T) {
	f, task := newSourceFixture(t)
	f.git(f.source, "update-server-info")
	backend := http.FileServer(http.Dir(f.root))
	const user, password = "inline-user", "inline-password"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	u.User = url.UserPassword(user, password)
	u.Path = "/origin.git"
	task.Source = u.String()
	var progress bytes.Buffer
	out, err := Run(t.Context(), task, Options{StateDir: f.state, Progress: &progress})
	require.NoError(t, err)
	wantOutcome(t, out, OutcomeDelivered)
	for _, output := range []string{
		progress.String(), f.read(filepath.Join(out.Repository, "config")),
		f.read(filepath.Join(out.EvidenceDir, recordFile)),
		f.git(out.Repository, "show", out.EvidenceRef+":"+recordFile),
		f.read(filepath.Join(out.EvidenceDir, "attempt-1", "agent.log")),
	} {
		assert.NotContains(t, output, user)
		assert.NotContains(t, output, password)
	}
	u.Path = "/missing.git"
	task.Source = u.String()
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), user)
	assert.NotContains(t, err.Error(), password)
}

func TestRemoteSourceKeepsAskBeforeAndCostLimits(t *testing.T) {
	f, task := newSourceFixture(t)
	f.change("ask before result", func(dir string) {
		body, err := json.Marshal(
			Contract{Test: "test -f base.txt", AskBefore: []string{"result.txt"}},
		)
		require.NoError(t, err)
		f.write(filepath.Join(dir, contractFile), string(body))
	})
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	assert.Contains(t, waiting.Question, "approve result.txt")
	task.Answer = "approve result.txt"
	wantOutcome(t, f.run(task, nil), OutcomeDelivered)

	task.Answer, task.MaxCostUSD = "", 0.4
	task.MaxAttempts, task.MaxMinutes = 2, 3
	task.Agent = `echo '{"cost_usd":0.5}'; exit 1`
	limited := f.run(task, nil)
	wantOutcome(t, limited, OutcomeNeedsPerson)
	assert.Contains(t, limited.Reason, "the limit for this run is $0.40")
	assert.Equal(t, 3, limited.Spent.LimitMinute)
}
