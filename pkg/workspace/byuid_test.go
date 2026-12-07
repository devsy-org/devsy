package workspace

import (
	"os"
	"path/filepath"
	"testing"

	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	byUIDFirst        = "uid-1"
	byUIDOtherContext = "other"
)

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
	setupTestPathManager(t)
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
	setupTestPathManager(t)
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
