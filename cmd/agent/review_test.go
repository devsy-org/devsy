package agent

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/require"
)

func TestReviewedKeepDoesNotFallBackToAnOlderHelper(t *testing.T) {
	c, fake := testClient(
		failing("unknown command review for agent-task"),
		failing("unknown flag: --review-id"),
	)
	ref := TaskRef{Workspace: "ws", Name: fixName}
	tasks := Tasks{client: c}
	_, err := tasks.Review(t.Context(), ref)
	require.ErrorIs(t, err, errOldHelper)
	_, err = tasks.Keep(t.Context(), KeepRequest{TaskRef: ref, ReviewID: "observed"})
	require.ErrorContains(t, err, "unknown flag")
	require.Len(t, fake.scripts, 2)
	require.Contains(t, fake.scripts[1], "'--review-id=observed'")
}

func TestReviewRecognizesHelpFromAnOlderHelper(t *testing.T) {
	c, _ := testClient(func(s batch.Streams) error {
		_, err := s.Stdout.Write([]byte("USAGE: devsy internal agent-task <subcommand>\n"))
		return err
	})
	_, err := (&Tasks{client: c}).Review(t.Context(), TaskRef{Workspace: "ws", Name: fixName})
	require.ErrorIs(t, err, errOldHelper)
	require.ErrorContains(t, err, "workspace up ws")
}

func TestReviewOutput(t *testing.T) {
	client, _ := testClient()
	var out bytes.Buffer
	review := &agenttask.Review{State: &agenttask.State{Name: fixName}, Diff: "+line\n"}
	require.NoError(t, client.printReview(t.Context(), &out, "ws", review))
	require.Contains(t, out.String(), "Diff truncated")
	client.flags.ResultFormat = "json"
	out.Reset()
	require.NoError(t, client.printReview(t.Context(), &out, "ws", review))
	require.NotContains(t, out.String(), `"id":`)
	review.ID = "fix:1:2:tree"
	out.Reset()
	require.NoError(t, client.printReview(t.Context(), &out, "ws", review))
	var decoded agenttask.Review
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	require.Equal(t, review, &decoded)
}

func TestReviewOffersGuardedCommandsOnlyForTheCurrentTurn(t *testing.T) {
	state := &agenttask.State{Name: fixName, Status: agenttask.StatusDone, Turn: 2, Files: 1}
	review := &agenttask.Review{State: state, ID: "fix:123:2:tree", Diff: "+line\n"}
	for _, tc := range []struct {
		name   string
		latest *agenttask.State
		show   bool
	}{
		{"current", state, true},
		{"history", &agenttask.State{Name: otherName, Status: agenttask.StatusDone, Files: 1}, false},
		{"new turn", &agenttask.State{Name: fixName, Status: agenttask.StatusDone, Turn: 3, Files: 1}, false},
		{"missing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testClient(reply(agenttask.Reply{Tasks: []*agenttask.State{tc.latest}}))
			c.context = teamContext
			var out bytes.Buffer
			require.NoError(t, c.printReview(t.Context(), &out, "ws", review))
			require.Contains(t, out.String(), "+line")
			for _, verb := range []string{"keep", "discard"} {
				command := "devsy agent " + verb
				if tc.show {
					require.Contains(
						t,
						out.String(),
						command+" ws fix --review-id=fix:123:2:tree --context=team",
					)
				} else {
					require.NotContains(t, out.String(), command)
				}
			}
		})
	}
}

func TestKeepRefusesAnExplicitlyEmptyReviewID(t *testing.T) {
	cmd := newKeepCmd(nil)
	cmd.SetArgs([]string{"ws", fixName, "--review-id="})
	require.ErrorContains(t, cmd.Execute(), "--review-id cannot be empty")
}

func TestReviewedDiscardFailsClosedWithAnOlderHelper(t *testing.T) {
	for _, response := range []struct {
		name  string
		reply func(batch.Streams) error
	}{
		{"unknown command", failing(`unknown command "discard-guarded" for "devsy internal agent-task"`)},
		{"help with no reply", func(s batch.Streams) error {
			_, err := s.Stdout.Write([]byte("Usage: devsy internal agent-task <subcommand>\n"))
			return err
		}},
	} {
		t.Run(response.name, func(t *testing.T) {
			c, fake := testClient(response.reply)
			err := c.discard(t.Context(), TaskRef{Workspace: "ws", Name: fixName}, "observed")
			require.ErrorIs(t, err, errOldHelper)
			require.ErrorContains(t, err, "devsy workspace up ws")
			require.Len(t, fake.scripts, 1)
			require.Contains(t, fake.scripts[0], "'discard-guarded' 'fix' '--review-id=observed'")
		})
	}
}

func TestDiscardRefusesAMissingGuardOrTask(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ws", fixName, "--review-id="}, "--review-id cannot be empty"},
		{[]string{"ws", fixName, "--review-id=  "}, "--review-id cannot be empty"},
		{[]string{"ws", fixName, "--review-id"}, "flag needs an argument: --review-id"},
		{[]string{"ws", "--review-id=observed"}, "--review-id requires a task name"},
	} {
		cmd := newDiscardCmd(nil)
		cmd.SetArgs(tc.args)
		require.ErrorContains(t, cmd.Execute(), tc.want)
	}
}

func TestReviewRejectsADifferentTask(t *testing.T) {
	c, _ := testClient(reply(agenttask.Reply{Review: &agenttask.Review{
		State: &agenttask.State{Name: otherName}, ID: "earlier",
	}}))
	_, err := (&Tasks{client: c}).Review(t.Context(), TaskRef{Workspace: "ws", Name: fixName})
	require.ErrorContains(t, err, "requested task")
}
