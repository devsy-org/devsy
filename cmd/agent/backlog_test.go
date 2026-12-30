package agent

import (
	"bytes"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/stretchr/testify/require"
)

func TestWaitSkipsFinishedLogBacklog(t *testing.T) {
	state := &agenttask.State{Name: fixName, Status: agenttask.StatusDone, OutputBytes: 11}
	first := reply(agenttask.Reply{Poll: &agenttask.PollResult{
		State: state, Data: []byte("one"), Offset: 3,
	}})
	last := reply(agenttask.Reply{Poll: &agenttask.PollResult{
		State: state, Data: []byte("twothree"), Offset: 11,
	}})
	target := [2]string{"ws", fixName}
	c, fake := testClient(first, last)
	require.NoError(t, c.watch(t.Context(), target[0], target[1], nil))
	require.Len(t, fake.scripts, 1)

	c, fake = testClient(first, last)
	var log bytes.Buffer
	require.NoError(t, c.watch(t.Context(), target[0], target[1], &log))
	require.Len(t, fake.scripts, 2)
	require.Contains(t, fake.scripts[1], "'--offset' '3'")
	require.Equal(t, "onetwothree", log.String())
}

func TestWaitReconnectsAtReportedEnd(t *testing.T) {
	running := &agenttask.State{Name: fixName, Status: agenttask.StatusRunning, OutputBytes: 900000}
	done := &agenttask.State{Name: fixName, Status: agenttask.StatusDone, OutputBytes: 900004}
	c, fake := testClient(
		reply(
			agenttask.Reply{
				Poll: &agenttask.PollResult{State: running, Offset: 3, Data: []byte("one")},
			},
		),
		failing("ssh: connection reset"),
		reply(agenttask.Reply{Poll: &agenttask.PollResult{State: done, Offset: 900004}}),
	)
	f := c.follower([2]string{"ws", ""}, nil, true)
	_, err := f.step(t.Context())
	require.ErrorIs(t, err, errMore)
	f.delay = time.Millisecond
	got, err := f.run(t.Context())
	require.NoError(t, err)
	require.Equal(t, done, got)
	require.Len(t, fake.scripts, 3)
	for _, script := range fake.scripts[1:] {
		require.Contains(t, script, "'--offset' '900000'")
		require.Contains(t, script, "'"+fixName+"'")
	}
}
