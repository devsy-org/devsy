package agent

import (
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/stretchr/testify/require"
)

func TestRecentOutputReadsOnlyOnePageOfTheNamedTask(t *testing.T) {
	page := &agenttask.PollResult{
		State: &agenttask.State{Name: fixName, Status: agenttask.StatusRunning, Turn: 2},
		Data:  []byte("tail"), Offset: 90000,
	}
	c, fake := testClient(reply(agenttask.Reply{Poll: page}))
	tasks := Tasks{client: c}
	ref := TaskRef{Workspace: "ws", Name: fixName}
	got, err := tasks.RecentOutput(t.Context(), ref, 4)
	require.NoError(t, err)
	require.Equal(t, page, got)
	require.Len(t, fake.scripts, 1)
	require.Contains(t, fake.scripts[0], "'poll' '--offset' '-4' 'fix'")
	require.NotContains(t, fake.scripts[0], "--wait")
}

func TestRecentOutputRejectsTheWrongTask(t *testing.T) {
	other := &agenttask.PollResult{State: &agenttask.State{Name: otherName}}
	c, _ := testClient(reply(agenttask.Reply{Poll: other}), failing("unavailable"))
	tasks := Tasks{client: c}
	ref := TaskRef{Workspace: "ws", Name: fixName}
	_, err := tasks.RecentOutput(t.Context(), ref, 4)
	require.ErrorContains(t, err, "requested task")
	_, err = tasks.RecentOutput(t.Context(), ref, 4)
	require.ErrorIs(t, err, errUnreachable)
}
