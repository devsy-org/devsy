package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/stretchr/testify/require"
)

func TestWaitRejectsNegativeTimeout(t *testing.T) {
	cmd := newWaitCmd(&flags.GlobalFlags{})
	cmd.SetArgs([]string{"ws", "--timeout=-1s"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "--timeout cannot be negative")
}

func TestWaitDeadlineIncludesReconnect(t *testing.T) {
	running := &agenttask.State{Name: fixName, Status: agenttask.StatusRunning}
	done := &agenttask.State{Name: fixName, Status: agenttask.StatusDone}
	c, fake := testClient(
		reply(agenttask.Reply{Poll: &agenttask.PollResult{State: running}}),
		failing("ssh: connection reset"),
		reply(agenttask.Reply{Poll: &agenttask.PollResult{State: done}}),
	)
	c.flags.ResultFormat = output.ModeJSON
	var out bytes.Buffer
	err := c.wait(t.Context(), [2]string{"ws", ""}, 100*time.Millisecond, &out)
	require.Empty(t, out.String())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, fake.scripts, 2)
	require.Contains(t, fake.scripts[1], "'poll'")
	require.Contains(t, fake.scripts[1], "'"+fixName+"'")
	require.NoError(t, c.wait(t.Context(), [2]string{"ws", fixName}, 0, &out))
	var result View
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	require.Equal(t, agenttask.StatusDone, result.Status)
}

func TestWaitReturnsObservedQuestion(t *testing.T) {
	t.Setenv("DEVSY_UI", "")
	original := terminal.IsTerminalOut
	terminal.IsTerminalOut = false
	t.Cleanup(func() { terminal.IsTerminalOut = original })
	for _, format := range []string{output.ModeJSON, "auto", output.ModeText, output.ModePlain} {
		t.Run(format, func(t *testing.T) {
			state := &agenttask.State{
				Name: fixName, Status: agenttask.StatusWaiting, Turn: 2,
				Question: "Which?", QuestionID: "fix-2-abc", Options: []string{"A", "B"},
			}
			poll := &agenttask.PollResult{State: state, Data: []byte("unrelated output")}
			c, fake := testClient(reply(agenttask.Reply{Poll: poll}))
			c.flags.ResultFormat = format
			var out bytes.Buffer
			err := c.wait(t.Context(), [2]string{"ws", ""}, 0, &out)
			var exit *exitError
			require.ErrorAs(t, err, &exit)
			require.Equal(t, 1, exit.ExitCode())
			require.Len(t, fake.scripts, 1)
			if format == output.ModePlain || format == output.ModeText {
				require.Empty(t, out.String())
				return
			}
			var result View
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			require.Equal(t, View{Workspace: "ws", State: state}, result)
		})
	}
}

func TestWaitJSONDoesNotReportAnInterruptedWatchAsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c, _ := testClient(failing("disconnected"))
	c.flags.ResultFormat = output.ModeJSON
	var out bytes.Buffer
	err := c.wait(ctx, [2]string{"ws", fixName}, 0, &out)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, out.String())
}

func TestWaitKeepsTaskOutcomeBeforeDeadline(t *testing.T) {
	state := &agenttask.State{Name: fixName, Status: agenttask.StatusWaiting, Question: "Which?"}
	c, fake := testClient(reply(agenttask.Reply{Poll: &agenttask.PollResult{State: state}}))
	err := c.wait(t.Context(), [2]string{"ws", fixName}, time.Minute, io.Discard)
	var exit *exitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 1, exit.ExitCode())
	require.ErrorContains(t, err, "Which?")
	require.Len(t, fake.scripts, 1)
}
