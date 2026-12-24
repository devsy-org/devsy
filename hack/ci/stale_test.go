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
			`{"id":1,"status":"queued","head_sha":"abc"},` +
			`{"id":2,"status":"completed","head_sha":"abc"},` +
			`{"id":3,"status":"in_progress","head_sha":"other"}]}`,
	}}
	var out bytes.Buffer

	cmd := rerunCommand{runner: fake, stdout: &out}

	err := cmd.cancelStale(context.Background(), testRepo, "abc")

	require.NoError(t, err)
	require.Equal(t, "cancelled run 1\n", out.String())
}
