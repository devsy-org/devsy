package mcp

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestSetupRunsKeepsTheRequestedScope(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	store, err := workspacelogs.OpenDefault()
	require.NoError(t, err)
	g := &flags.GlobalFlags{Context: config.DefaultContext}
	out, err := handleSetupRuns(t.Context(), g, setupRunsInput{})
	require.NoError(t, err)
	require.Equal(t, []setupRun{}, out.Runs)
	for _, name := range []string{"old", "removed"} {
		_, err := store.CreateRun(workspacelogs.RunSpec{
			Context: g.Context, WorkspaceIDAtStart: name, WorkspaceUID: name, Command: "up",
		})
		require.NoError(t, err)
	}
	_, err = store.CreateRun(workspacelogs.RunSpec{Context: "other", Command: "up"})
	require.NoError(t, err)
	out, err = handleSetupRuns(t.Context(), g, setupRunsInput{})
	require.NoError(t, err)
	require.Len(t, out.Runs, 2)
	require.ElementsMatch(t, []string{"old", "removed"}, []string{
		out.Runs[0].WorkspaceAtStart, out.Runs[1].WorkspaceAtStart,
	})
	for _, in := range []setupRunsInput{
		{Name: "missing"}, {After: "not-a-cursor"}, {Limit: -1}, {Limit: workspacelogs.MaxIndexLimit + 1},
	} {
		_, err = handleSetupRuns(t.Context(), g, in)
		require.Error(t, err)
	}
	g.Owner = platform.SelfOwnerFilter
	_, err = handleSetupRuns(t.Context(), g, setupRunsInput{})
	require.ErrorContains(t, err, "name is required")
}
