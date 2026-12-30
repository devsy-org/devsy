package agent

import (
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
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

func TestReviewRejectsADifferentTask(t *testing.T) {
	c, _ := testClient(reply(agenttask.Reply{Review: &agenttask.Review{
		State: &agenttask.State{Name: "replacement"}, ID: "earlier",
	}}))
	_, err := (&Tasks{client: c}).Review(t.Context(), TaskRef{Workspace: "ws", Name: fixName})
	require.ErrorContains(t, err, "requested task")
}
