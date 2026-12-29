package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestSetupTargetBindsHistoryBeforeOpeningAClient(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	cfg, err := config.LoadConfig(testCtx, "")
	require.NoError(t, err)
	cmd := &LogsCmd{GlobalFlags: &flags.GlobalFlags{}}
	ws := &provider.Workspace{
		ID: "ws", UID: testUID, Context: testCtx,
		Provider: provider.WorkspaceProviderConfig{Name: "offline-provider"},
		Machine:  provider.WorkspaceMachineConfig{ID: "missing-machine"},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	store := newStore(t)
	original := seedRun(t, store, ws.UID)
	original.hook(workspacelogs.InvocationSucceeded, nil)
	original.write(workspacelogs.StreamStdout, "saved output\n")
	original.finish()
	cmd.RunID = original.runID
	selected, err := cmd.resolveTarget(cfg, []string{ws.ID})
	require.NoError(t, err)
	reader := newHarness(store, cmd.setupLogsFlags, newRefresher(selected), false)
	require.NoError(t, reader.reader.run(t.Context(), selected))
	require.Contains(t, reader.out.String(), "saved output")
	require.Empty(t, reader.errOut.String())
	ws.UID = "replacement"
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	replaced, err := cmd.resolveTarget(cfg, []string{ws.ID})
	require.NoError(t, err)
	require.ErrorContains(t, reader.reader.run(t.Context(), replaced), "another workspace")
}

func TestSetupTargetPreservesOwnerAndMissingWorkspaceScope(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvConfig, "")
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	cfg, err := config.LoadConfig(testCtx, "")
	require.NoError(t, err)
	cmd := &LogsCmd{GlobalFlags: &flags.GlobalFlags{Owner: platform.SelfOwnerFilter}}
	ws := &provider.Workspace{
		ID:       "ws",
		UID:      testUID,
		Context:  testCtx,
		Platform: &provider.PlatformMetadata{},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	_, err = cmd.resolveTarget(cfg, []string{ws.ID})
	require.ErrorContains(t, err, "owner")
	_, err = cmd.resolveTarget(cfg, nil)
	require.ErrorContains(t, err, "owner")
	cmd.Owner = ""
	args := []string{"removed"}
	_, err = cmd.resolveTarget(cfg, args)
	require.Error(t, err)
	cmd.RunID = workspacelogs.NewID()
	removed, err := cmd.resolveTarget(cfg, args)
	require.NoError(t, err)
	require.Empty(t, removed.uid)
	require.Equal(t, args[0], removed.workspaceID)
}
