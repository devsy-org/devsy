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
	require.NoError(t, client.printReview(&out, review))
	require.Contains(t, out.String(), "Diff truncated")
	client.flags.ResultFormat = "json"
	out.Reset()
	require.NoError(t, client.printReview(&out, review))
	require.NotContains(t, out.String(), `"id":`)
	review.ID = "fix:1:2:tree"
	out.Reset()
	require.NoError(t, client.printReview(&out, review))
	var decoded agenttask.Review
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	require.Equal(t, review, &decoded)
}

func TestKeepRefusesAnExplicitlyEmptyReviewID(t *testing.T) {
	cmd := newKeepCmd(nil)
	cmd.SetArgs([]string{"ws", fixName, "--review-id="})
	require.ErrorContains(t, cmd.Execute(), "--review-id cannot be empty")
}

func TestReviewRejectsADifferentTask(t *testing.T) {
	c, _ := testClient(reply(agenttask.Reply{Review: &agenttask.Review{
		State: &agenttask.State{Name: otherName}, ID: "earlier",
	}}))
	_, err := (&Tasks{client: c}).Review(t.Context(), TaskRef{Workspace: "ws", Name: fixName})
	require.ErrorContains(t, err, "requested task")
}
