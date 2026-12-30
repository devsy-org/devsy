package workspace

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/stretchr/testify/require"
)

const waitOperation = "wait"

func TestOperationWaitReportsOnlyTheTerminalResult(t *testing.T) {
	id := seedFollowTask(t, followSucceeded)
	got := runTaskCommand(t, waitOperation, id, "--result-format", formatJSON)
	require.NoError(t, got.err)
	require.Empty(t, got.stderr)
	var result struct {
		Kind    string `json:"kind"`
		Outcome string `json:"outcome"`
	}
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &result))
	require.Equal(t, "result", result.Kind)
	require.Equal(t, "success", result.Outcome)
	text := runTaskCommand(t, waitOperation, id, "--result-format", followFormatText, "--timeout=0")
	require.NoError(t, text.err)
	require.Equal(t, "task "+id+": succeeded\n", text.stdout)
	require.Empty(t, text.stderr)
}

func TestOperationWaitKeepsTheWorkerError(t *testing.T) {
	id := seedFollowTask(t, followFailed)
	got := runTaskCommand(t, waitOperation, id, "--result-format", formatJSON)
	var failure *clierr.CLIError
	require.ErrorAs(t, got.err, &failure)
	require.Contains(t, failure.Message, "worker exploded")
	require.Empty(t, got.stdout)
	require.Empty(t, got.stderr)
}

func TestOperationWaitLeavesTheWorkerAlone(t *testing.T) {
	id := seedFollowTask(t, followRunning)
	store, err := task.NewStore()
	require.NoError(t, err)
	worker := store.Open(id)
	require.NoError(t, worker.HoldWorkerLock())
	t.Cleanup(func() { require.NoError(t, worker.ReleaseWorkerLock()) })
	got := runTaskCommand(t, waitOperation, id, "--timeout=25ms")
	require.ErrorIs(t, got.err, context.DeadlineExceeded)
	require.Empty(t, got.stdout)
	require.Empty(t, got.stderr)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opts := followTaskOptions{id: id, interval: time.Second}
	_, err = waitForTask(ctx, store, opts, func(*task.State) { cancel() })
	require.ErrorIs(t, err, context.Canceled)
	state, err := store.Get(id)
	require.NoError(t, err)
	require.False(t, state.Status.Terminal())
	require.False(t, state.CancelRequested)
	require.NoError(t, worker.Succeed(nil))
	require.NoError(t, runTaskCommand(t, waitOperation, id).err)
}

func TestOperationWaitSeesCompletionOnTheNextPoll(t *testing.T) {
	store, err := task.NewStoreAt(t.TempDir())
	require.NoError(t, err)
	worker, err := store.Create(task.CreateOptions{Command: "up", RunID: "run-one"})
	require.NoError(t, err)
	require.NoError(t, worker.HoldWorkerLock())
	t.Cleanup(func() { require.NoError(t, worker.ReleaseWorkerLock()) })
	opts := followTaskOptions{id: worker.ID(), interval: time.Millisecond}
	var states []task.Status
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result, err := waitForTask(ctx, store, opts, func(state *task.State) {
		states = append(states, state.Status)
		if state.Status == task.StatusPending {
			require.NoError(t, worker.Succeed(nil))
		}
	})
	require.NoError(t, err)
	require.Equal(t, []task.Status{task.StatusPending, task.StatusSucceeded}, states)
	require.Equal(t, "run-one", result.RunID)
}

func TestOperationWaitRejectsBadArguments(t *testing.T) {
	id := seedFollowTask(t, followSucceeded)
	for _, args := range [][]string{
		{waitOperation},
		{waitOperation, id, id},
		{waitOperation, id, "--timeout=-1s"},
		{waitOperation, "missing"},
	} {
		got := runTaskCommand(t, args...)
		require.Error(t, got.err)
		require.Empty(t, got.stdout)
	}
}
