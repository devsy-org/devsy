package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fixName     = "fix"
	askName     = "ask"
	otherName   = "other"
	teamContext = "team"
)

type fakeWorkspaces struct {
	scripts []string
	answers []func(streams batch.Streams) error
}

func (f *fakeWorkspaces) Exec(_ context.Context, _ string, streams batch.Streams) error {
	f.scripts = append(f.scripts, streams.Script)
	if len(f.answers) == 0 {
		return errors.New("no answer prepared")
	}
	answer := f.answers[0]
	f.answers = f.answers[1:]
	return answer(streams)
}

func reply(reply agenttask.Reply) func(batch.Streams) error {
	return func(streams batch.Streams) error {
		_, _ = fmt.Fprintln(streams.Stdout, "noise before the answer")
		return agenttask.WriteReply(streams.Stdout, reply)
	}
}

func failing(stderr string) func(batch.Streams) error {
	return func(streams batch.Streams) error {
		_, _ = fmt.Fprintln(streams.Stderr, stderr)
		return errors.New("exit status 1")
	}
}

func testClient(answers ...func(batch.Streams) error) (*client, *fakeWorkspaces) {
	fake := &fakeWorkspaces{answers: answers}
	return &client{
		flags:      &flags.GlobalFlags{ResultFormat: "plain"},
		workspaces: fake,
		helper:     "/usr/local/bin/devsy",
	}, fake
}

func TestRequestTravelsOnStdinNotInArguments(t *testing.T) {
	c, fake := testClient(reply(agenttask.Reply{State: &agenttask.State{Name: fixName}}))
	state, err := c.request(t.Context(), "ws", "start", agenttask.Request{
		Name: fixName, Command: "agent", Env: []string{"TOKEN=secret-value"},
	})
	require.NoError(t, err)
	assert.Equal(t, fixName, state.Name)
	script := fake.scripts[0]
	assert.True(t, strings.HasPrefix(script,
		"exec /usr/local/bin/devsy internal agent-task 'start' <<'DEVSY_AGENT_TASK_REQUEST'\n"))
	assert.NotContains(t, script, "secret-value")
}

func TestGuardedAnswerDoesNotFallBackToLegacyContinue(t *testing.T) {
	c, fake := testClient()
	delivered := false
	fake.answers = []func(batch.Streams) error{
		func(streams batch.Streams) error {
			if strings.Contains(streams.Script, "'continue'") {
				delivered = true
				return reply(agenttask.Reply{State: &agenttask.State{Name: fixName}})(streams)
			}
			return failing(
				`unknown command "continue-guarded" for "devsy internal agent-task"`,
			)(
				streams,
			)
		},
	}
	_, err := c.request(t.Context(), "ws", "continue", agenttask.Request{
		Name: fixName, Answer: "Yes", QuestionID: "obsolete",
	})
	require.ErrorIs(t, err, errOldHelper)
	assert.False(t, delivered)
	assert.Len(t, fake.scripts, 1)
}

func TestRequiredSetupRefusalDoesNotRetryOrReportLostConnection(t *testing.T) {
	c, fake := testClient(failing("setup run one has not passed"))
	c.setup.Run = "one"
	_, err := c.request(
		t.Context(),
		"ws",
		"start",
		agenttask.Request{Name: fixName, Command: "agent"},
	)
	require.ErrorContains(t, err, "setup run one has not passed")
	require.NotErrorIs(t, err, errUnreachable)
	require.Len(t, fake.scripts, 1)
}

func TestOlderHelperAndStoppedWorkspaceAreExplained(t *testing.T) {
	c, _ := testClient(
		failing(
			`"devsy internal agent-task" is not available inside a workspace; run it elsewhere`,
		),
		failing("Error: container abc is not running (status: exited)"),
		reply(agenttask.Reply{Error: "task fix is still running"}),
	)
	_, err := c.list(t.Context(), "ws")
	require.ErrorIs(t, err, errOldHelper)
	assert.Contains(t, err.Error(), "devsy workspace up ws")
	assert.False(t, retryable(err))

	_, err = c.list(t.Context(), "ws")
	require.ErrorIs(t, err, errUnreachable)
	assert.Contains(t, err.Error(), "is not running")

	_, err = c.list(t.Context(), "ws")
	require.EqualError(t, err, "task fix is still running")
	assert.False(t, retryable(err))
}

func TestFollowResumesAtTheSameByteAfterALostConnection(t *testing.T) {
	running := &agenttask.State{Name: fixName, Status: agenttask.StatusRunning, OutputBytes: 6}
	done := &agenttask.State{Name: fixName, Status: agenttask.StatusDone, OutputBytes: 12}
	c, fake := testClient(
		reply(
			agenttask.Reply{
				Poll: &agenttask.PollResult{State: running, Offset: 6, Data: []byte("first\n")},
			},
		),
		failing("ssh: connection reset"),
		reply(
			agenttask.Reply{
				Poll: &agenttask.PollResult{State: done, Offset: 12, Data: []byte("second")},
			},
		),
	)
	var out bytes.Buffer
	state, err := c.follow(t.Context(), [2]string{"ws", ""}, &out, true)
	require.NoError(t, err)
	assert.Equal(t, agenttask.StatusDone, state.Status)
	assert.Equal(t, "first\nsecond", out.String())
	require.Len(t, fake.scripts, 3)
	assert.Contains(t, fake.scripts[0], "'--offset' '0'")
	assert.Contains(t, fake.scripts[1], "'--offset' '6'")
	assert.Contains(t, fake.scripts[2], "'--offset' '6'")
	assert.Contains(t, fake.scripts[2], "'"+fixName+"'")
}

func TestStatusTableSaysWhatToDoNext(t *testing.T) {
	c, _ := testClient()
	var out bytes.Buffer
	require.NoError(t, c.print(&out, []View{
		{Workspace: "ws", State: &agenttask.State{
			Name:       askName,
			Status:     agenttask.StatusWaiting,
			Question:   "which way?",
			QuestionID: "ask-1",
		}},
		{Workspace: "ws", State: &agenttask.State{
			Name: "older", Status: agenttask.StatusDone, BaseTree: "t", Files: 1,
		}},
		{Workspace: otherName, State: &agenttask.State{
			Name:     fixName,
			Status:   agenttask.StatusDone,
			BaseTree: "t",
			Files:    2,
			Added:    5,
			Removed:  1,
		}},
		{Workspace: "off", Unreachable: "stopped"},
	}))
	text := out.String()
	assert.Contains(t, text, "which way?")
	assert.Contains(t, text, "2 files +5 -1")
	assert.Contains(
		t,
		text,
		`ask: answer with: devsy agent answer ws --name=ask --question-id=ask-1 "..."`,
	)
	assert.Contains(t, text, "fix: review with: devsy agent review other fix\n")
	assert.Contains(t, text, "1 file +0 -0")
	assert.NotContains(t, text, "devsy agent keep")
	assert.NotContains(t, text, "devsy agent discard")
	assert.NotContains(t, text, "older: review")
	assert.Contains(t, text, "not checked: off")
}

func TestNamedStatusHints(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state agenttask.State
		want  string
	}{
		{
			"failed",
			agenttask.State{Status: agenttask.StatusFailed, Files: 1},
			"run it again with: devsy agent resume 'other workspace' --name=fix",
		},
		{
			"no login",
			agenttask.State{Status: agenttask.StatusNoLogin},
			"sign in and run again: devsy agent resume 'other workspace' --name=fix --pass-env NAME",
		},
		{"unchanged", agenttask.State{Status: agenttask.StatusDone}, ""},
		{"kept", agenttask.State{Status: agenttask.StatusDone, Files: 1, Kept: true}, ""},
		{"discarded", agenttask.State{Status: agenttask.StatusDone, Files: 1, Discarded: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.state.Name = fixName
			c, _ := testClient()
			assert.Equal(t, tc.want, c.hint("other workspace", &tc.state))
		})
	}
}

func TestStatusRetainsEarlierQuestionsWithoutSuggestingUnguardedAnswers(t *testing.T) {
	c, _ := testClient()
	c.context = teamContext
	var out bytes.Buffer
	require.NoError(t, c.print(&out, []View{
		{Workspace: "ws", State: &agenttask.State{Name: fixName, Status: agenttask.StatusDone}},
		{
			Workspace: "ws",
			State: &agenttask.State{
				Name:       askName,
				Status:     agenttask.StatusWaiting,
				QuestionID: "q2",
			},
		},
		{Workspace: "ws", State: &agenttask.State{Name: "old", Status: agenttask.StatusWaiting}},
	}))
	assert.Contains(
		t,
		out.String(),
		"devsy agent answer ws --name=ask --question-id=q2 --context=team",
	)
	assert.NotContains(t, out.String(), "--name=old")
}

func TestStatusJSONHasNoTextHints(t *testing.T) {
	c, _ := testClient()
	c.flags.ResultFormat = "json"
	views := []View{
		{
			Workspace: otherName,
			State:     &agenttask.State{Name: fixName, Status: agenttask.StatusDone, Files: 2},
		},
		{Workspace: "off", Unreachable: "stopped"},
	}
	var out bytes.Buffer
	require.NoError(t, c.print(&out, views))
	var decoded []View
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	assert.Equal(t, views, decoded)
	assert.Contains(t, out.String(), `"files": 2`)
	assert.NotContains(t, out.String(), "review with:")
}

func TestSlug(t *testing.T) {
	assert.Equal(t, "fix-the-login-redirect", slug("Fix the login redirect!"))
	assert.Equal(t, "task", slug("???"))
	assert.NoError(t, agenttask.ValidName(slug(strings.Repeat("Very long words ", 10))))
}

func hostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := batch.GitOutput(t.Context(), batch.GitCall{Dir: dir}, args...)
	require.NoError(t, err, strings.Join(args, " "))
	return strings.TrimSpace(out)
}

func hostRepo(t *testing.T) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	hostGit(t, dir, "init", "-q", "-b", "main")
	hostGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit", "-q", "--allow-empty", "-m", "start")
	return dir, hostGit(t, dir, "rev-parse", "HEAD")
}

func keptElsewhere(
	t *testing.T,
	from, base string,
) (state *agenttask.State, bundle func(batch.Streams) error) {
	t.Helper()
	far := t.TempDir()
	hostGit(t, far, "clone", "-q", from, ".")
	hostGit(t, far, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit", "-q", "--allow-empty", "-m", "result")
	commit := hostGit(t, far, "rev-parse", "HEAD")
	hostGit(t, far, "update-ref", agenttask.KeptRef(fixName), commit)
	state = &agenttask.State{
		Name: fixName, BaseHead: base, Kept: true, KeptBranch: "agent/fix", KeptCommit: commit,
	}
	return state, func(streams batch.Streams) error {
		return batch.Git(t.Context(), batch.GitCall{Dir: far, Stdout: streams.Stdout},
			"bundle", "create", "--quiet", "-", agenttask.KeptRef(fixName))
	}
}

func TestKeepBringsTheBranchToTheLocalRepositoryWithoutOverwriting(t *testing.T) {
	local, base := hostRepo(t)
	state, bundle := keptElsewhere(t, local, base)
	kept := reply(agenttask.Reply{State: state})
	before := reply(agenttask.Reply{State: &agenttask.State{Name: fixName, BaseHead: base}})

	c, fake := testClient(before, kept, bundle)
	request := KeepRequest{
		Workspace: "ws", Name: fixName, Branch: "agent/fix", Source: local,
	}
	require.NoError(t, c.keep(t.Context(), request))
	assert.Equal(t, state.KeptCommit, hostGit(t, local, "rev-parse", "agent/fix"))
	assert.Equal(t, "main", hostGit(t, local, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Contains(t, fake.scripts[2], "'bundle' '--have' '"+base+"'")

	c, fake = testClient(kept, reply(agenttask.Reply{State: state}))
	require.NoError(t, c.keep(t.Context(), request))
	assert.Len(t, fake.scripts, 2)

	hostGit(t, local, "branch", "mine", base)
	c, fake = testClient(before)
	request.Branch = "mine"
	err := c.keep(t.Context(), request)
	require.ErrorContains(t, err, "already exists")
	assert.Len(t, fake.scripts, 1)
	assert.Equal(t, base, hostGit(t, local, "rev-parse", "mine"))
}

func TestKeepBringsTheBranchFromAnUnrelatedFolder(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	local, base := hostRepo(t)
	state, bundle := keptElsewhere(t, local, base)
	unrelated := t.TempDir()
	hostGit(t, unrelated, "init", "-q", "-b", "main")
	hostGit(t, unrelated, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit", "-q", "--allow-empty", "-m", "another start")
	t.Chdir(unrelated)
	c, _ := testClient(
		reply(agenttask.Reply{Tasks: []*agenttask.State{{Name: fixName, BaseHead: base}}}),
		func(streams batch.Streams) error {
			_, err := fmt.Fprintln(streams.Stdout, "file://"+filepath.ToSlash(local))
			return err
		},
		reply(agenttask.Reply{State: state}), bundle,
	)
	view, err := c.kept(
		t.Context(),
		KeepRequest{Workspace: "ws", Branch: "agent/fix"},
	)
	require.NoError(t, err)
	require.DirExists(t, view.DeliveredTo)
	assert.Equal(t, state.KeptCommit, hostGit(t, view.DeliveredTo, "rev-parse", "agent/fix"))
	assert.Equal(t, base, hostGit(t, view.DeliveredTo, "rev-parse", "agent/fix^"))
	assert.Empty(t, hostGit(t, unrelated, "branch", "--list", "agent/fix"))
}
