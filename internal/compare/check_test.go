package compare

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/require"
)

const otherHost = "another"

func savedChange(t *testing.T, f *fixture) *Comparison {
	t.Helper()
	opts := f.options(Agent{Name: writerAgent, Command: "echo saved > result; rm README.md"})
	c, err := New("proof", opts)
	require.NoError(t, err)
	require.NoError(t, f.runner.Run(t.Context(), c))
	return c
}

func TestCheckUsesSavedTreeAndRemovesOnlyTheFreshWorkspace(t *testing.T) {
	f := newFixture(t)
	c := savedChange(t, f)
	cand := state(t, c, writerAgent)
	before := *cand
	require.NoError(t, os.WriteFile(filepath.Join(f.source, "result"), []byte("later"), 0o600))
	other := &localWorkspaces{dirs: map[string]string{}}
	f.runner.Workspaces = func(provider string) batch.Workspaces {
		require.Equal(t, otherHost, provider)
		return other
	}
	req := CheckRequest{
		Provider: otherHost,
		Command:  "test ! -f README.md; grep -qx saved result; echo modified > result",
		Log:      io.Discard,
	}
	result, err := f.runner.Check(t.Context(), c, cand, req)
	require.NoError(t, err)
	require.True(t, result.Passed)
	require.Equal(t, cand.Tree, result.Tree)
	require.Equal(t, before, *cand)
	require.Len(t, other.deleted, 1)
	require.NotEqual(t, cand.Workspace, other.deleted[0])
	require.NoDirExists(t, other.dirs[other.deleted[0]])
	require.Equal(t, "?? result", runGit(t, f.source, "status", "--porcelain"))
	req.Command = "exit 7"
	failed, err := f.runner.Check(t.Context(), c, cand, req)
	require.Error(t, err)
	require.False(t, failed.Passed)
	require.Len(t, other.deleted, 2)
}

type changedWorkspace struct {
	*localWorkspaces
	cancel    context.CancelFunc
	removeErr error
}

func (w *changedWorkspace) Up(ctx context.Context, request batch.UpRequest) error {
	if w.cancel != nil {
		w.cancel()
		return ctx.Err()
	}
	if err := w.localWorkspaces.Up(ctx, request); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(request.Dir, "result"), []byte("changed"), 0o600)
}

func (w *changedWorkspace) Delete(ctx context.Context, id string, log io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(w.removeErr, w.localWorkspaces.Delete(ctx, id, log))
}

func TestCheckRefusesDriftAndStillCleansUpAfterCancellation(t *testing.T) {
	f := newFixture(t)
	c := savedChange(t, f)
	cand := state(t, c, writerAgent)
	ws := &changedWorkspace{localWorkspaces: &localWorkspaces{dirs: map[string]string{}}}
	f.runner.Workspaces = func(string) batch.Workspaces { return ws }
	req := CheckRequest{Provider: otherHost, Command: noop, Log: io.Discard}
	cand.Unsaved = true
	_, err := f.runner.Check(t.Context(), c, cand, req)
	require.ErrorContains(t, err, "not saved")
	cand.Unsaved = false
	_, err = f.runner.Check(t.Context(), c, cand, CheckRequest{Provider: otherHost})
	require.ErrorContains(t, err, "test command")
	require.Zero(t, ws.ups)
	result, err := f.runner.Check(t.Context(), c, cand, req)
	require.ErrorContains(t, err, "differ")
	require.Nil(t, result)
	require.Len(t, ws.deleted, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ws.cancel, ws.removeErr = cancel, os.ErrPermission
	_, err = f.runner.Check(ctx, c, cand, req)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, os.ErrPermission)
	require.Len(t, ws.deleted, 2)
	require.ErrorContains(t, err, ws.deleted[1])
}
