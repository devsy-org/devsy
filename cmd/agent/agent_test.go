package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixName = "fix"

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
	require.NoError(t, c.print(&out, []taskView{
		{Workspace: "ws", State: &agenttask.State{
			Name: "ask", Status: agenttask.StatusWaiting, Question: "which way?",
		}},
		{Workspace: "ws", State: &agenttask.State{
			Name: "older", Status: agenttask.StatusDone, BaseTree: "t", Files: 1,
		}},
		{Workspace: "other", State: &agenttask.State{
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
	assert.Contains(t, text, `ask: answer with: devsy agent answer ws "..."`)
	assert.Contains(t, text, "fix: review with: devsy agent diff other")
	assert.NotContains(t, text, "older: review")
	assert.Contains(t, text, "not checked: off")
}

func TestSlug(t *testing.T) {
	assert.Equal(t, "fix-the-login-redirect", slug("Fix the login redirect!"))
	assert.Equal(t, "task", slug("???"))
	assert.NoError(t, agenttask.ValidName(slug(strings.Repeat("Very long words ", 10))))
}
