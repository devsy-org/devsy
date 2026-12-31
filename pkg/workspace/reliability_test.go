package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveKeepsAWorkspaceItCannotLoad(t *testing.T) {
	setupTestPathManager(t)
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts: map[string]*config.ContextConfig{
			testDefaultContext: {Providers: map[string]*config.ProviderConfig{}},
		},
	}

	dir, err := provider.GetWorkspaceDir(testDefaultContext, "broken")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	record := filepath.Join(dir, provider.WorkspaceConfigFile)
	require.NoError(t, os.WriteFile(record, []byte("{not json"), 0o600))
	content, err := provider.GetWorkspaceContentDir(testDefaultContext, "broken")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(content, 0o750))
	work := filepath.Join(content, "uncommitted.txt")
	require.NoError(t, os.WriteFile(work, []byte("work"), 0o600))

	_, err = resolveWorkspace(context.Background(), devsyConfig, ResolveParams{
		Args: []string{"broken"},
	})

	require.ErrorContains(t, err, "left untouched")
	assert.FileExists(t, record)
	assert.FileExists(t, work)
}

func TestWorkspaceCreationIsSerialized(t *testing.T) {
	setupTestPathManager(t)
	unlock, err := lockWorkspaceCreation(context.Background(), testDefaultContext, "twice")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = lockWorkspaceCreation(ctx, testDefaultContext, "twice")
	require.ErrorIs(t, err, context.DeadlineExceeded)

	unlock()
	again, err := lockWorkspaceCreation(context.Background(), testDefaultContext, "twice")
	require.NoError(t, err)
	again()
}

func TestSnapshotRestoreLeavesAnExistingWorkspaceAlone(t *testing.T) {
	setupTestPathManager(t)
	devsyConfig := &config.Config{DefaultContext: testDefaultContext}
	require.NoError(t, provider.SaveWorkspaceConfig(&provider.Workspace{
		ID:      "mine",
		Context: testDefaultContext,
		Source:  provider.WorkspaceSource{GitRepository: "https://example.com/repo"},
	}))

	_, err := reuseWorkspace(devsyConfig, "mine", ResolveParams{
		Source: &provider.WorkspaceSource{Snapshot: "registry.example/s:mine-1"},
	})

	require.ErrorContains(t, err, "was not created from this snapshot")
}

const testRemoteProvider = "remote"

func TestRenameUsesSavedIdentityWithoutAgentFile(t *testing.T) {
	_, ws := seedRenameWorkspace(t, false)
	ws.UID = encoding.CreateNewUID(ws.Context, ws.ID)
	cfg := provider.ProviderAgentConfig{Local: config.BoolTrue}
	result := &devcontainerconfig.Result{ContainerDetails: &devcontainerconfig.ContainerDetails{}}
	labels := map[string]string{config.DevcontainerIDLabel: "base-ubuntu"}
	result.ContainerDetails.Config.Labels = labels
	require.ErrorContains(t, checkLocalRename(ws, cfg, result), "--display-name")
	labels[config.DevcontainerIDLabel] = ws.UID
	require.NoError(t, checkLocalRename(ws, cfg, result))
	labels[config.DockerWorkspaceIDLabel] = ws.UID
	require.ErrorContains(t, checkLocalRename(ws, cfg, result), "--display-name")
	delete(labels, config.DockerWorkspaceIDLabel)
	ws.UID = "legacy"
	labels[config.DevcontainerIDLabel] = ws.ID
	require.NoError(t, checkLocalRename(ws, cfg, result))
}

func TestRenameRefusesToLeaveRemoteFilesBehind(t *testing.T) {
	setupTestPathManager(t)
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts: map[string]*config.ContextConfig{
			testDefaultContext: {Providers: map[string]*config.ProviderConfig{}},
		},
	}
	require.NoError(t, provider.SaveProviderConfig(testDefaultContext, &provider.ProviderConfig{
		Name: testRemoteProvider,
		Exec: provider.ProviderCommands{Command: []string{updateNoopCommand}},
	}))
	ws := &provider.Workspace{
		ID:       "old",
		Context:  testDefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: testRemoteProvider},
	}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))

	require.NoError(t, checkRenameKeepsFiles(devsyConfig, ws), "never started")

	require.NoError(t, provider.SaveWorkspaceResult(ws, &devcontainerconfig.Result{}))
	require.ErrorContains(t, checkRenameKeepsFiles(devsyConfig, ws), "leave them behind")
}
