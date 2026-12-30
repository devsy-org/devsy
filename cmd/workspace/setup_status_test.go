package workspace

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/stretchr/testify/require"
)

func TestSetupStatusPinsRunAcrossRefresh(t *testing.T) {
	s := newStore(t)
	run := seedRun(t, s, testUID)
	run.hook(workspacelogs.InvocationDeferred, nil)
	require.NoError(t, s.SetCommandState(run.runID, workspacelogs.CommandSucceeded))
	refresh := &fakeRefresher{onRefresh: func(int) {
		later := seedRun(t, s, testUID)
		later.hook(workspacelogs.InvocationSucceeded, new(0))
		later.finish()
		run.write(workspacelogs.StreamStdout, "hidden setup output")
		run.hook(workspacelogs.InvocationFailed, new(7))
		run.finish()
	}}
	h := newHarness(s, setupLogsFlags{RunID: run.runID}, refresh, true)
	v, err := h.reader.setupStatus(t.Context(), target(), time.Second)
	require.NoError(t, err)
	require.Equal(t, run.runID, v.RunID)
	require.True(t, v.Complete)
	require.False(t, v.Passed)
	require.Equal(t, []string{run.inv}, v.Failed)
	data, err := json.Marshal(v)
	require.NoError(t, err)
	require.NotContains(t, string(data), "hidden setup output")
}

func TestSetupStatusRequiresCompleteResults(t *testing.T) {
	for _, state := range []workspacelogs.InvocationState{
		workspacelogs.InvocationSucceeded, workspacelogs.InvocationSkipped,
		workspacelogs.InvocationCanceled, workspacelogs.InvocationRunning,
	} {
		t.Run(string(state), func(t *testing.T) {
			s := newStore(t)
			run := seedRun(t, s, testUID)
			run.hook(state, nil)
			run.finish()
			require.NoError(t, s.SetCommandState(run.runID, workspacelogs.CommandSucceeded))
			ref := &fakeRefresher{}
			h := newHarness(s, setupLogsFlags{RunID: run.runID}, ref, true)
			v, err := h.reader.setupStatus(t.Context(), target(), 0)
			require.NoError(t, err)
			require.Equal(
				t,
				state == workspacelogs.InvocationSucceeded ||
					state == workspacelogs.InvocationSkipped,
				v.Passed,
			)
			require.Zero(t, ref.calls)
			require.NoError(t, s.SetCommandState(run.runID, workspacelogs.CommandFailed))
			v, err = h.reader.setupStatus(t.Context(), target(), 0)
			require.NoError(t, err)
			require.False(t, v.Passed)
		})
	}
}

func TestSetupStatusDoesNotFollowReplacementsOrStopTheWriter(t *testing.T) {
	s := newStore(t)
	run := seedRun(t, s, testUID)
	run.hook(workspacelogs.InvocationRunning, nil)
	ref := &fakeRefresher{}
	h := newHarness(s, setupLogsFlags{RunID: run.runID}, ref, true)
	other := target()
	other.uid = "different"
	_, err := h.reader.setupStatus(t.Context(), other, 0)
	require.ErrorContains(t, err, "another workspace")
	require.Zero(t, ref.calls)
	v, err := h.reader.setupStatus(t.Context(), target(), 0)
	require.NoError(t, err)
	require.False(t, v.Complete)
	require.False(t, v.Passed)
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, err = h.reader.setupStatus(ctx, target(), time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	run.hook(workspacelogs.InvocationSucceeded, new(0))
	run.finish()
	require.NoError(t, s.SetCommandState(run.runID, workspacelogs.CommandSucceeded))
	v, err = h.reader.setupStatus(t.Context(), target(), 0)
	require.NoError(t, err)
	require.True(t, v.Passed)
}
