package workspace

import (
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/internal/task"
	"github.com/stretchr/testify/require"
)

func TestOperationListByWorkspace(t *testing.T) {
	unassigned := seedFollowTask(t, followSucceeded)
	store, err := task.NewStore()
	require.NoError(t, err)
	create := func(id string) string {
		t.Helper()
		job, err := store.Create(task.CreateOptions{Command: "up", WorkspaceID: id})
		require.NoError(t, err)
		return job.ID()
	}
	first := create("shop")
	require.NoError(t, store.Open(first).Succeed(nil))
	other := create("shop-dev")
	second := create("shop")
	list := func(args ...string) []string {
		t.Helper()
		got := runTaskCommand(
			t,
			append([]string{"list", "--result-format", formatJSON}, args...)...)
		require.NoError(t, got.err)
		var states []task.State
		require.NoError(t, json.Unmarshal([]byte(got.stdout), &states))
		require.NotNil(t, states)
		ids := make([]string, len(states))
		for i, state := range states {
			ids[i] = state.ID
		}
		return ids
	}
	require.Equal(t, []string{second, first}, list("--workspace=shop"))
	require.Empty(t, list("--workspace=absent"))
	require.ElementsMatch(t, []string{unassigned, first, other, second}, list())
	got := runTaskCommand(t, "ls", "--workspace=shop", "--result-format", followFormatText)
	require.NoError(t, got.err)
	require.Contains(t, got.stdout, first)
	require.Contains(t, got.stdout, second)
	require.NotContains(t, got.stdout, other)
	empty := runTaskCommand(t, "list", "--workspace=")
	require.ErrorContains(t, empty.err, "--workspace must not be empty")
	require.Empty(t, empty.stdout)
}
