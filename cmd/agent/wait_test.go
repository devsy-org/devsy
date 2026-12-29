package agent

import (
	"context"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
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
	err := c.wait(t.Context(), [2]string{"ws", ""}, 100*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, fake.scripts, 2)
	require.Contains(t, fake.scripts[1], "'poll'")
	require.Contains(t, fake.scripts[1], "'"+fixName+"'")
	require.NoError(t, c.wait(t.Context(), [2]string{"ws", fixName}, 0))
}

func TestWaitKeepsTaskOutcomeBeforeDeadline(t *testing.T) {
	state := &agenttask.State{Name: fixName, Status: agenttask.StatusWaiting, Question: "Which?"}
	c, fake := testClient(reply(agenttask.Reply{Poll: &agenttask.PollResult{State: state}}))
	err := c.wait(t.Context(), [2]string{"ws", fixName}, time.Minute)
	var exit *exitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 1, exit.ExitCode())
	require.ErrorContains(t, err, "Which?")
	require.Len(t, fake.scripts, 1)
}
