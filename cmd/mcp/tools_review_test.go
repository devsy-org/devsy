package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentKeepRefusesIncompleteReviewSelectors(t *testing.T) {
	empty, id := "", "reviewed"
	cmd := &ServeCmd{}
	_, err := cmd.agentKeep(
		t.Context(),
		agentKeepInput{Workspace: "ws", Name: "write", ReviewID: &empty},
	)
	require.ErrorContains(t, err, "review_id")
	_, err = cmd.agentKeep(t.Context(), agentKeepInput{Workspace: "ws", ReviewID: &id})
	require.ErrorContains(t, err, "name")
}
