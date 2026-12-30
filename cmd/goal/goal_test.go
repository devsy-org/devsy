package goal

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	builtIn      = "claude"
	sourceBranch = "refs/heads/main"
	taskFileName = "task.json"
)

func TestSplitAgent(t *testing.T) {
	cases := map[string][2]string{
		builtIn:                     {builtIn, ""},
		"mine=run-agent --fast":     {"mine", "run-agent --fast"},
		"sh /tmp/a.sh X=1":          {"sh /tmp/a.sh X=1", ""},
		"checker=printf x > y; a=b": {"checker", "printf x > y; a=b"},
	}
	for input, want := range cases {
		name, command := splitAgent(input)
		if name != want[0] || command != want[1] {
			t.Errorf("splitAgent(%q) = %q, %q; want %q, %q", input, name, command, want[0], want[1])
		}
	}
}

func TestSlugFitsATaskID(t *testing.T) {
	got := slug("Show a yearly price of $90 a year on the pricing page, please!")
	if got != "show-a-yearly-price-of-90-a-year-on-the" {
		t.Fatalf("slug = %q", got)
	}
}

func TestTaskFromFlags(t *testing.T) {
	source := t.TempDir()
	cmd := &runCmd{
		goal: "Add a footer link", source: source, base: "main", agent: builtIn, planner: "codex",
		checks:   []string{"footer=curl -fsS \"$DEVSY_URL/\" | grep -q a=b"},
		attempts: 3, deliver: goal.DeliverBranch,
	}
	task, err := cmd.task()
	if err != nil {
		t.Fatal(err)
	}
	want := goal.Task{
		ID: "add-a-footer-link", Goal: "Add a footer link", Source: source, Base: "main",
		AgentName: builtIn, PlannerName: "codex", Deliver: goal.DeliverBranch, MaxAttempts: 3,
		Checks:    []goal.Check{{Name: "footer", Run: "curl -fsS \"$DEVSY_URL/\" | grep -q a=b"}},
		Workspace: &goal.WorkspaceSpec{},
	}
	if !reflect.DeepEqual(task, want) {
		t.Fatalf("task = %+v, want %+v", task, want)
	}
	cmd.checks = []string{"no-command"}
	if _, err := cmd.task(); err == nil {
		t.Fatal("a check without a command was accepted")
	}
}

func TestGoalChecksKeepTheirExecutionStage(t *testing.T) {
	cmd := runCmd{
		checks:     []string{"site=curl -fsS $DEVSY_URL"},
		testChecks: []string{"file=test -s result.txt", "value=grep -q 'x=y' result.txt"},
	}
	task, err := cmd.task()
	require.NoError(t, err)
	require.Equal(t, []goal.Check{
		{Name: "site", Run: "curl -fsS $DEVSY_URL"},
		{Name: "file", Run: "test -s result.txt", Stage: goal.StageTest},
		{Name: "value", Run: "grep -q 'x=y' result.txt", Stage: goal.StageTest},
	}, task.Checks)
	for _, entry := range []string{"missing", "=empty", "empty="} {
		cmd.testChecks = []string{entry}
		_, err = cmd.task()
		require.ErrorContains(t, err, "--test-check")
	}
	cmd.testChecks = []string{"file=test -s result.txt"}
	cmd.file = taskFileName
	_, err = cmd.task()
	require.ErrorContains(t, err, "cannot be used with --file")
}

func TestRemoteTaskFileCannotApproveRelease(t *testing.T) {
	dir, seed, origin := commandSource(t)
	task := commandTask(t)
	task.Source = (&url.URL{Scheme: "file", Path: filepath.ToSlash(origin)}).String()
	task.Deliver, task.Answer = goal.DeliverMerge, goal.AnswerRelease
	path := commandTaskFile(t, dir, task)
	base := commandGit(t, seed, "rev-parse", "HEAD")
	args := []string{"--file", path, "--state", filepath.Join(dir, "state")}
	for range 2 {
		out, err := runGoalCmd(t, args...)
		var exit *clierr.CommandExitError
		require.ErrorAs(t, err, &exit)
		require.Equal(t, exitNeedsPerson, exit.Code)
		assert.Equal(t, goal.AnswerRelease, out.Awaiting)
		assert.Equal(t, base, commandGit(t, origin, "rev-parse", sourceBranch))
	}
	out, err := runGoalCmd(t, append(args, "--answer", goal.AnswerRelease)...)
	require.NoError(t, err)
	assert.Equal(t, goal.OutcomeDelivered, out.Outcome)
	assert.NotEqual(t, base, out.Commit)
	assert.Equal(t, out.Commit, commandGit(t, origin, "rev-parse", sourceBranch))
}

func TestSourceAndGeneratedWorkspacesUseSeparateContexts(t *testing.T) {
	dir, seed, _ := commandSource(t)
	t.Setenv("DEVSY_CONTEXT", "remote")
	t.Setenv("DEVSY_PROVIDER", "remote-provider")
	t.Setenv("GOAL_SOURCE_CONTEXT", "remote")
	t.Setenv("GOAL_SOURCE_PROVIDER", "remote-provider")
	t.Setenv("GOAL_SOURCE_DIR", seed)
	t.Setenv("GOAL_WORKSPACE_CONTEXT", "local")
	t.Setenv("GOAL_WORKSPACE_PROVIDER", "docker")
	task := commandTask(t)
	task.Source = "source-workspace"
	path := commandTaskFile(t, dir, task)
	out, err := runGoalCmd(t, "--file", path, "--state", filepath.Join(dir, "state"),
		"--context", "remote", "--provider", "remote-provider",
		"--workspace-context", "local", "--workspace-provider", "docker")
	require.NoError(t, err)
	assert.Equal(t, commandGit(t, seed, "rev-parse", "HEAD"), out.BaseCommit)
	assert.Equal(t, goal.OutcomeDelivered, out.Outcome)
}

func TestGoalCheckProviderDoesNotMoveWriterOrSource(t *testing.T) {
	dir, seed, _ := commandSource(t)
	t.Setenv("GOAL_SOURCE_CONTEXT", "remote")
	t.Setenv("GOAL_SOURCE_PROVIDER", "incus")
	t.Setenv("GOAL_SOURCE_DIR", seed)
	t.Setenv("GOAL_WORKSPACE_PROVIDER", "writer-host")
	t.Setenv("GOAL_CHECK_PROVIDER", "test-host")
	task := commandTask(t)
	task.Source = "source-workspace"
	path := commandTaskFile(t, dir, task)
	args := []string{
		"--file",
		path,
		"--state",
		filepath.Join(dir, "state"),
		"--context",
		"remote",
		"--provider",
		"incus",
		"--workspace-provider",
		"writer-host",
		"--check-provider",
		"test-host",
	}
	out, err := runGoalCmd(t, args...)
	require.NoError(t, err)
	require.Equal(t, goal.OutcomeDelivered, out.Outcome)
	require.Equal(t, "test-host", out.CheckProvider)
	args[len(args)-1] = "other-host"
	t.Setenv("GOAL_CHECK_PROVIDER", "other-host")
	other, err := runGoalCmd(t, args...)
	require.NoError(t, err)
	require.Equal(t, "other-host", other.CheckProvider)
	require.NotEqual(t, out.Request, other.Request)
}

func commandSource(t *testing.T) (dir, seed, origin string) {
	t.Helper()
	dir = t.TempDir()
	seed, origin = filepath.Join(dir, "seed"), filepath.Join(dir, "origin.git")
	commandGit(t, dir, "init", "-qb", "main", seed)
	require.NoError(t, os.Mkdir(filepath.Join(seed, ".devsy"), 0o750))
	path := filepath.Join(seed, ".devsy", "delivery.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"test":"test -d .devsy"}`), 0o600))
	commandGit(t, seed, "add", ".")
	commandGit(t, seed, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"commit", "-qm", "base")
	commandGit(t, dir, "clone", "-q", "--bare", seed, origin)
	return dir, seed, origin
}

func commandGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := batch.GitOutput(t.Context(), batch.GitCall{Dir: dir}, args...)
	require.NoError(t, err)
	return strings.TrimSpace(out)
}

func commandTask(t *testing.T) goal.Task {
	t.Helper()
	devsy, err := filepath.Abs("../../internal/goal/testdata/devsy-standin.sh")
	require.NoError(t, err)
	return goal.Task{
		ID:        "cli-test",
		Goal:      "Produce a result",
		Agent:     "echo result > result.txt",
		Workspace: &goal.WorkspaceSpec{Devsy: devsy},
		Checks: []goal.Check{
			{Name: "result-created", Run: "test -s result.txt", Stage: goal.StageTest},
		},
	}
}

func commandTaskFile(t *testing.T, dir string, task goal.Task) string {
	t.Helper()
	raw, err := json.Marshal(task)
	require.NoError(t, err)
	path := filepath.Join(dir, taskFileName)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	return path
}

func runGoalCmd(t *testing.T, args ...string) (goal.Record, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	global := &flags.GlobalFlags{ResultFormat: "json"}
	cmd := NewRunCmd(global)
	cmd.Flags().StringVar(&global.Context, "context", "", "")
	cmd.Flags().StringVar(&global.Provider, "provider", "", "")
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err := cmd.ExecuteContext(t.Context())
	var record goal.Record
	if stdout.Len() > 0 {
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &record), "%s", stderr.String())
	}
	return record, err
}

func TestLimitFlagsAreNotIgnoredWithATaskFile(t *testing.T) {
	for _, cmd := range []*runCmd{
		{file: taskFileName, keys: []string{"anthropic"}},
		{file: taskFileName, allowHosts: []string{"registry.npmjs.org"}},
	} {
		_, err := cmd.task()
		if err == nil || !strings.Contains(err.Error(), "cannot be used with --file") {
			t.Fatalf("err = %v", err)
		}
	}
}
