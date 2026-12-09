package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	renameOldID    = "app"
	renameNewID    = "app-renamed"
	renameFileName = "uncommitted.txt"
)

// seedRenameWorkspace creates a workspace record under renameOldID and, when
// withContent is set, a content dir holding a file the user has not committed.
func seedRenameWorkspace(t *testing.T, withContent bool) (RenameOptions, *provider.Workspace) {
	t.Helper()
	setupTestPathManager(t)

	ws := &provider.Workspace{ID: renameOldID, Context: testDefaultContext}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))

	if withContent {
		contentDir, err := provider.GetWorkspaceContentDir(testDefaultContext, renameOldID)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(contentDir, 0o750))
		require.NoError(t, os.WriteFile(
			filepath.Join(contentDir, renameFileName), []byte("work"), 0o600,
		))
	}

	return RenameOptions{
		DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
		OldName:     renameOldID,
		NewName:     renameNewID,
	}, ws
}

func contentPath(t *testing.T, id string) string {
	t.Helper()
	dir, err := provider.GetWorkspaceContentDir(testDefaultContext, id)
	require.NoError(t, err)
	return dir
}

func TestRelocateWorkspace_MovesContentWithWorkspace(t *testing.T) {
	opts, ws := seedRenameWorkspace(t, true)

	require.NoError(t, relocateWorkspace(opts, ws))

	require.FileExists(t, filepath.Join(contentPath(t, renameNewID), renameFileName))
	require.NoDirExists(t, contentPath(t, renameOldID))
	require.True(t, provider.WorkspaceExists(testDefaultContext, renameNewID))
}

func TestRenameThenDelete_KeepsContentUntilDeleteAndLeavesNoOrphan(t *testing.T) {
	opts, ws := seedRenameWorkspace(t, true)
	require.NoError(t, relocateWorkspace(opts, ws))

	// A delete of any workspace sweeps content dirs with no workspace dir.
	SweepOrphanContentDirs(testDefaultContext)
	require.FileExists(t, filepath.Join(contentPath(t, renameNewID), renameFileName))

	require.NoError(t, clientimplementation.DeleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context:       testDefaultContext,
			WorkspaceID:   renameNewID,
			SSHConfigPath: filepath.Join(t.TempDir(), "ssh_config"),
		},
	))

	require.NoDirExists(t, contentPath(t, renameNewID))
	require.NoDirExists(t, contentPath(t, renameOldID))
	require.False(t, provider.WorkspaceExists(testDefaultContext, renameNewID))
}

func TestRelocateWorkspace_ContentTargetTakenLeavesWorkspaceUntouched(t *testing.T) {
	opts, ws := seedRenameWorkspace(t, true)

	taken := contentPath(t, renameNewID)
	require.NoError(t, os.MkdirAll(taken, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(taken, "other.txt"), []byte("x"), 0o600))

	require.Error(t, relocateWorkspace(opts, ws))

	require.True(t, provider.WorkspaceExists(testDefaultContext, renameOldID))
	require.False(t, provider.WorkspaceExists(testDefaultContext, renameNewID))
	require.FileExists(t, filepath.Join(contentPath(t, renameOldID), renameFileName))
	require.FileExists(t, filepath.Join(taken, "other.txt"))
}

func TestRelocateWorkspace_NoContentDirStillRenames(t *testing.T) {
	opts, ws := seedRenameWorkspace(t, false)

	require.NoError(t, relocateWorkspace(opts, ws))

	require.True(t, provider.WorkspaceExists(testDefaultContext, renameNewID))
	require.NoDirExists(t, contentPath(t, renameNewID))
}

func TestRelocateWorkspace_WorkspaceDirTargetTakenRollsContentBack(t *testing.T) {
	opts, ws := seedRenameWorkspace(t, true)

	// A non-empty target makes the workspace dir move fail after the content
	// dir has already moved.
	takenWorkspace, err := provider.GetWorkspaceDir(testDefaultContext, renameNewID)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(takenWorkspace, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(takenWorkspace, "other.txt"), []byte("x"), 0o600))

	require.Error(t, relocateWorkspace(opts, ws))

	require.FileExists(t, filepath.Join(contentPath(t, renameOldID), renameFileName))
	require.NoDirExists(t, contentPath(t, renameNewID))
	require.True(t, provider.WorkspaceExists(testDefaultContext, renameOldID))
}

// A delete sweeps orphan content dirs. While a rename holds the presentation
// lock between its content move and its workspace dir move, the sweep must
// wait instead of treating the renamed content dir as an orphan.
func TestDeleteCleanup_WaitsForRenameInFlight(t *testing.T) {
	opts, _ := seedRenameWorkspace(t, true)

	unlock, err := lockPresentation()
	require.NoError(t, err)
	released := false
	release := func() {
		if !released {
			released = true
			unlock()
		}
	}
	t.Cleanup(release)

	// Rename midway: content is under the new ID, the workspace dir is not.
	moved, err := moveWorkspaceContent(opts.DevsyConfig, renameOldID, renameNewID)
	require.NoError(t, err)
	require.True(t, moved)

	done := make(chan error, 1)
	go func() {
		done <- cleanupDeletedWorkspaceFiles(
			context.Background(),
			DeleteOptions{DevsyConfig: opts.DevsyConfig},
		)
	}()

	select {
	case err := <-done:
		require.FailNow(t, "cleanup finished while rename held the lock", "err: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.FileExists(t, filepath.Join(contentPath(t, renameNewID), renameFileName))

	require.NoError(t, moveWorkspace(opts.DevsyConfig, renameOldID, renameNewID))
	release()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "cleanup did not resume after the lock was released")
	}
	require.FileExists(t, filepath.Join(contentPath(t, renameNewID), renameFileName))
	require.True(t, provider.WorkspaceExists(testDefaultContext, renameNewID))
}
