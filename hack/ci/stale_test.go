package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCancelStaleCancelsOnlyUnfinishedRunsOfTheCommit(t *testing.T) {
	t.Parallel()
	fake := &rerunFakeRunner{outputs: map[string]string{
		"repos/o/r/actions/runs": `{"workflow_runs":[` +
			`{"id":1,"head_branch":"mine","status":"queued","head_sha":"abc"},` +
			`{"id":2,"head_branch":"mine","status":"completed","head_sha":"abc"},` +
			`{"id":3,"head_branch":"mine","status":"in_progress","head_sha":"other"},` +
			`{"id":4,"status":"queued","head_sha":"abc","head_branch":"twin"},` +
			`{"id":5,"status":"queued","head_sha":"abc","head_branch":"mine",` +
			`"created_at":"2026-01-02T00:00:00Z"}]}`,
	}}
	var out bytes.Buffer

	cmd := rerunCommand{runner: fake, stdout: &out}

	err := cmd.cancelStale(context.Background(), testRepo, closedPull{
		sha: "abc", branch: "mine", closedAt: "2026-01-01T00:00:00Z",
	})

	require.NoError(t, err)
	require.Equal(t, "cancelled run 1\n", out.String())
}
