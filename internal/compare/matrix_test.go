package compare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/require"
)

type matrixWorkspace struct {
	*localWorkspaces
	removeErr error
}

func (w matrixWorkspace) Delete(ctx context.Context, id string, log io.Writer) error {
	return errors.Join(w.localWorkspaces.Delete(ctx, id, log), w.removeErr)
}

func TestMatrixReportsPartialChecksInRequestOrder(t *testing.T) {
	const readyProvider, downProvider, leftoverProvider = "ready", "down", "leftover"
	f := newFixture(t)
	c := savedChange(t, f)
	candidate := state(t, c, writerAgent)
	before := *candidate
	ready := &localWorkspaces{dirs: map[string]string{}}
	broken := &localWorkspaces{dirs: map[string]string{}, down: true}
	failedCleanup := &localWorkspaces{dirs: map[string]string{}}
	denied := errors.New("secret cleanup output")
	workspaces := map[string]batch.Workspaces{
		readyProvider:    ready,
		downProvider:     broken,
		leftoverProvider: matrixWorkspace{failedCleanup, denied},
	}
	f.runner.Workspaces = func(name string) batch.Workspaces { return workspaces[name] }
	req := MatrixRequest{
		Providers: []string{downProvider, readyProvider, leftoverProvider},
		Command:   "grep -qx saved result",
		Parallel:  2,
		Timeout:   time.Minute,
	}
	result, err := f.runner.Matrix(t.Context(), c, candidate, req)
	require.ErrorIs(t, err, denied)
	require.False(t, result.Passed)
	require.Equal(t, []TargetResult{
		{
			Provider:      downProvider,
			Phase:         MatrixPhasePreparation,
			Outcome:       MatrixOutcomeNotRun,
			Reason:        MatrixReasonPreparation,
			CleanupFailed: true,
		},
		{
			Provider: readyProvider,
			Ran:      true,
			Passed:   true,
			Phase:    MatrixPhaseCommand,
			Outcome:  MatrixOutcomePassed,
		},
		{
			Provider:      leftoverProvider,
			Ran:           true,
			Phase:         MatrixPhaseCommand,
			Outcome:       MatrixOutcomePassed,
			CleanupFailed: true,
		},
	}, result.Targets)
	encoded, marshalErr := json.Marshal(result)
	require.NoError(t, marshalErr)
	require.NotContains(t, string(encoded), "secret cleanup output")
	require.JSONEq(
		t,
		`{"provider":"leftover","ran":true,"passed":false,"phase":"command","outcome":"passed","cleanup_failed":true}`,
		string(mustMarshalTarget(t, result.Targets[2])),
	)
	require.Equal(t, before, *candidate)
	require.Equal(t, 1, ready.ups)
	require.Len(t, ready.deleted, 1)
	require.Len(t, failedCleanup.deleted, 1)
	require.NotEqual(t, ready.deleted[0], failedCleanup.deleted[0])
	req.Providers = []string{readyProvider}
	req.Command = "exit 7"
	result, err = f.runner.Matrix(t.Context(), c, candidate, req)
	require.Error(t, err)
	require.False(t, result.Passed)
	require.True(t, result.Targets[0].Ran)
	require.False(t, result.Targets[0].Passed)
	require.Equal(t, MatrixOutcomeFailed, result.Targets[0].Outcome)
	require.Equal(t, MatrixReasonCommand, result.Targets[0].Reason)
	req.Providers = []string{leftoverProvider}
	result, err = f.runner.Matrix(t.Context(), c, candidate, req)
	require.ErrorIs(t, err, denied)
	require.True(t, result.Targets[0].CleanupFailed)
	require.Equal(t, MatrixOutcomeFailed, result.Targets[0].Outcome)
	require.Equal(t, MatrixReasonCommand, result.Targets[0].Reason)
}

func mustMarshalTarget(t *testing.T, target TargetResult) []byte {
	t.Helper()
	encoded, err := json.Marshal(target)
	require.NoError(t, err)
	return encoded
}

func TestMatrixReasonsAreBounded(t *testing.T) {
	require.Equal(
		t,
		MatrixReasonTimeout,
		matrixReason(context.DeadlineExceeded, MatrixPhasePreparation),
	)
	require.Equal(t, MatrixReasonCanceled, matrixReason(context.Canceled, MatrixPhaseCommand))
	require.Equal(
		t,
		MatrixReasonPreparation,
		matrixReason(errors.New("private"), MatrixPhasePreparation),
	)
}

func TestMatrixRejectsDuplicateOrCancelledWorkBeforeLaunch(t *testing.T) {
	f := newFixture(t)
	c := savedChange(t, f)
	candidate := state(t, c, writerAgent)
	req := MatrixRequest{
		Providers: []string{otherHost, otherHost},
		Command:   noop,
		Timeout:   time.Minute,
		Parallel:  1,
	}
	f.runner.Workspaces = func(string) batch.Workspaces { t.Error("unexpected launch"); return f.workspaces }
	_, err := f.runner.Matrix(t.Context(), c, candidate, req)
	require.ErrorContains(t, err, "duplicate")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req.Providers = []string{otherHost}
	result, err := f.runner.Matrix(ctx, c, candidate, req)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, result.Passed)
	require.False(t, result.Targets[0].Ran)
	require.Equal(t, MatrixOutcomeNotRun, result.Targets[0].Outcome)
	require.Equal(t, MatrixReasonCanceled, result.Targets[0].Reason)
}
