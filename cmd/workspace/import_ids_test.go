package workspace

import (
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const escapingID = "../escape"

var unsafeImportIDs = []string{escapingID, "..", "a/b", `a\b`, "../../escape"}

// loadImportTestConfig loads the full config Run needs to list workspaces.
func loadImportTestConfig(t *testing.T) *config.Config {
	t.Helper()

	devsyConfig, err := config.LoadConfig(importTestContext, "")
	require.NoError(t, err)
	return devsyConfig
}

// assertNoEscapedDir fails if an ID such as "../name" or "../../name" created
// name in the context dir or in its parent.
func assertNoEscapedDir(t *testing.T, name string) {
	t.Helper()

	contextDir, err := config.DefaultPathManager().ContextDir(importTestContext)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(contextDir, name))
	assert.NoDirExists(t, filepath.Join(filepath.Dir(contextDir), name))
}

func TestImportRun_RejectsIDsThatAreNotSinglePathElements(t *testing.T) {
	for _, id := range unsafeImportIDs {
		for _, field := range []string{cmdWorkspace, "machine", "provider"} {
			t.Run(field+" "+id, func(t *testing.T) {
				setupImportTestHome(t)
				devsyConfig := loadImportTestConfig(t)
				cmd := &ImportCmd{
					GlobalFlags: &flags.GlobalFlags{},
					WorkspaceID: importTestID, MachineID: "m", ProviderID: "p",
				}
				switch field {
				case cmdWorkspace:
					cmd.WorkspaceID = id
				case "machine":
					cmd.MachineID = id
				default:
					cmd.ProviderID = id
				}
				exportConfig := &provider.ExportConfig{
					Workspace: &provider.ExportWorkspaceConfig{ID: importTestID},
					Machine:   &provider.ExportMachineConfig{ID: "m"},
					Provider:  &provider.ExportProviderConfig{ID: "p"},
				}

				err := cmd.Run(t.Context(), devsyConfig, exportConfig)

				require.ErrorIs(t, err, config.ErrInvalidPathElement)
				// Nothing may be written before the IDs are rejected, including
				// the parts whose own ID is fine.
				providerDir, dirErr := provider.GetProviderDir(importTestContext, "p")
				require.NoError(t, dirErr)
				assert.NoDirExists(t, providerDir)
				assertNoEscapedDir(t, "escape")
			})
		}
	}
}

func TestImportRun_RejectsIDsFromImportedData(t *testing.T) {
	setupImportTestHome(t)
	devsyConfig := loadImportTestConfig(t)
	cmd := &ImportCmd{GlobalFlags: &flags.GlobalFlags{}}
	exportConfig := &provider.ExportConfig{
		Workspace: &provider.ExportWorkspaceConfig{ID: "../escape-ws"},
		Provider:  &provider.ExportProviderConfig{ID: "p"},
	}

	err := cmd.Run(t.Context(), devsyConfig, exportConfig)

	require.ErrorIs(t, err, config.ErrInvalidPathElement)
	assertNoEscapedDir(t, "escape-ws")
}

func TestImportDirs_RejectUnsafeIDs(t *testing.T) {
	devsyConfig := setupImportTestHome(t)
	data := importArchive(t, &provider.Workspace{ID: importTestID, UID: importTestUID})
	exportConfig := &provider.ExportConfig{
		Workspace: &provider.ExportWorkspaceConfig{Data: data},
		Machine:   &provider.ExportMachineConfig{Data: data},
		Provider:  &provider.ExportProviderConfig{Data: data},
	}

	cmd := &ImportCmd{WorkspaceID: escapingID, MachineID: escapingID, ProviderID: escapingID}
	require.Error(t, cmd.importWorkspace(devsyConfig, exportConfig))
	require.Error(t, cmd.importMachine(devsyConfig, exportConfig))
	require.Error(t, cmd.importProvider(devsyConfig, exportConfig))

	assertNoEscapedDir(t, "escape")
}
