package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	byUIDFirst        = "uid-1"
	byUIDOtherContext = "other"
)

// isolateByUIDHome gives each test its own Devsy home. setupTestPathManager
// only redirects HOME and USERPROFILE, which the Windows path manager does not
// read (it uses LOCALAPPDATA), so records saved by one test were visible to
// the next and made a UID look ambiguous.
func isolateByUIDHome(t *testing.T) {
	t.Helper()
	setupTestPathManager(t)
	t.Setenv(config.EnvHome, t.TempDir())
}

func removeWorkspace(t *testing.T, id string) {
	t.Helper()
	dir, err := providerpkg.GetWorkspacesDir(testDefaultContext)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, id)))
}

func saveWorkspace(t *testing.T, ws *providerpkg.Workspace) {
	t.Helper()
	require.NoError(t, providerpkg.SaveWorkspaceConfig(ws))
}

func TestFindByUID(t *testing.T) {
	isolateByUIDHome(t)
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "one", UID: byUIDFirst, Context: testDefaultContext},
	)
	saveWorkspace(t, &providerpkg.Workspace{ID: "two", UID: "uid-2", Context: testDefaultContext})
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "dupa", UID: "uid-dup", Context: testDefaultContext},
	)
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "dupb", UID: "uid-dup", Context: testDefaultContext},
	)
	saveWorkspace(t, &providerpkg.Workspace{
		ID: "managed", UID: "uid-pro", Context: testDefaultContext,
		Platform: &providerpkg.PlatformMetadata{},
	})
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "elsewhere", UID: "uid-9", Context: byUIDOtherContext},
	)

	ws, err := FindByUID(testDefaultContext, "uid-2")
	require.NoError(t, err)
	require.Equal(t, "two", ws.ID)

	_, err = FindByUID(testDefaultContext, "uid-missing")
	require.ErrorIs(t, err, ErrUIDNotFound)
	_, err = FindByUID(testDefaultContext, "")
	require.ErrorIs(t, err, ErrUIDNotFound)
	_, err = FindByUID(testDefaultContext, "uid-dup")
	require.ErrorIs(t, err, ErrUIDAmbiguous)
	_, err = FindByUID(testDefaultContext, "uid-pro")
	require.ErrorIs(t, err, ErrPlatformManaged)
	_, err = FindByUID(testDefaultContext, "uid-9")
	require.ErrorIs(t, err, ErrUIDNotFound, "a UID is only found in its own context")
	ws, err = FindByUID(byUIDOtherContext, "uid-9")
	require.NoError(t, err)
	require.Equal(t, "elsewhere", ws.ID)
}

func TestFindByUIDFollowsRenameAndRejectsNameReuse(t *testing.T) {
	isolateByUIDHome(t)
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "old-name", UID: byUIDFirst, Context: testDefaultContext},
	)
	ws, err := FindByUID(testDefaultContext, byUIDFirst)
	require.NoError(t, err)
	require.Equal(t, "old-name", ws.ID)

	// A rename keeps the UID under a new ID.
	removeWorkspace(t, "old-name")
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "new-name", UID: byUIDFirst, Context: testDefaultContext},
	)
	ws, err = FindByUID(testDefaultContext, byUIDFirst)
	require.NoError(t, err)
	require.Equal(t, "new-name", ws.ID)

	// Delete and recreate under the same name gets a new UID: the old UID is gone.
	removeWorkspace(t, "new-name")
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "new-name", UID: "uid-2", Context: testDefaultContext},
	)
	_, err = FindByUID(testDefaultContext, byUIDFirst)
	require.ErrorIs(t, err, ErrUIDNotFound)
}

func TestFindByUIDIncompleteScanIsNotGone(t *testing.T) {
	isolateByUIDHome(t)
	saveWorkspace(t, &providerpkg.Workspace{ID: "ok", UID: "uid-ok", Context: testDefaultContext})
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: "bad", UID: byUIDFirst, Context: testDefaultContext},
	)
	dir, err := providerpkg.GetWorkspacesDir(testDefaultContext)
	require.NoError(t, err)
	cfg := filepath.Join(dir, "bad", providerpkg.WorkspaceConfigFile)
	// A corrupt record exists but cannot be read.
	require.NoError(t, os.WriteFile(cfg, []byte("{not json"), 0o600))

	_, err = FindByUID(testDefaultContext, byUIDFirst)
	require.ErrorIs(t, err, ErrScanIncomplete)
	require.NotErrorIs(t, err, ErrUIDNotFound)

	ws, err := FindByUID(testDefaultContext, "uid-ok")
	require.NoError(t, err)
	require.Equal(t, "ok", ws.ID)

	// A listed entry whose record is absent may have been renamed or removed
	// mid-scan, so it is not proof that the workspace is gone either.
	require.NoError(t, os.Remove(cfg))
	_, err = FindByUID(testDefaultContext, byUIDFirst)
	require.ErrorIs(t, err, ErrScanIncomplete)
	require.NotErrorIs(t, err, ErrUIDNotFound)
}

func TestScanLocalWorkspacesMarksVanishedEntryIncomplete(t *testing.T) {
	isolateByUIDHome(t)
	saveWorkspace(t, &providerpkg.Workspace{ID: "ok", UID: "uid-ok", Context: testDefaultContext})
	dir, err := providerpkg.GetWorkspacesDir(testDefaultContext)
	require.NoError(t, err)
	// The listing sees the directory, then the record is gone before the read.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "renamed-away"), 0o700))

	all, complete, err := scanLocalWorkspaces(testDefaultContext)

	require.NoError(t, err)
	require.False(t, complete)
	require.Len(t, all, 1)
}
