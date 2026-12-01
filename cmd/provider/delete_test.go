package provider

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	deleteTestContext  = "default"
	deleteTestProvider = "target"
)

func TestDeleteCmd_RejectsMultipleArgs(t *testing.T) {
	globalFlags := &flags.GlobalFlags{}
	cmd := NewDeleteCmd(globalFlags)
	err := cmd.Args(cmd, []string{"provider1", "provider2"})
	if err == nil {
		t.Fatal("expected error when passing multiple arguments to delete, got nil")
	}
}

func setupDeleteProvider(t *testing.T, defaultProvider string, createDir bool) *config.Config {
	t.Helper()
	cfg := setupProviderOperationTest(t)
	cfg.Current().Providers[deleteTestProvider] = &config.ProviderConfig{}
	cfg.Current().DefaultProvider = defaultProvider
	require.NoError(t, config.SaveConfig(cfg))
	if createDir {
		provider := &provider2.ProviderConfig{Name: deleteTestProvider}
		require.NoError(t, provider2.SaveProviderConfig(deleteTestContext, provider))
	}
	return cfg
}

func addDeletePlatform(t *testing.T, provider string) {
	t.Helper()
	instance := &provider2.PlatformInstance{
		Provider: provider,
		Host:     "example.com",
	}
	require.NoError(t, provider2.SavePlatformInstanceConfig(deleteTestContext, instance))
}

func addDeleteWorkspace(t *testing.T, provider string) {
	t.Helper()
	require.NoError(t, provider2.SaveWorkspaceConfig(&provider2.Workspace{
		ID: "workspace-one", UID: "workspace-uid-one", Context: deleteTestContext,
		Provider: provider2.WorkspaceProviderConfig{Name: provider},
	}))
}

func addDeletePlatformWorkspace(t *testing.T, provider string) {
	t.Helper()
	require.NoError(t, provider2.SaveWorkspaceConfig(&provider2.Workspace{
		ID: "platform-one", UID: "platform-uid-one", Context: deleteTestContext,
		Provider: provider2.WorkspaceProviderConfig{Name: provider},
		Platform: &provider2.PlatformMetadata{},
	}))
}

func assertDeleteState(t *testing.T, exists bool, defaultProvider string) {
	t.Helper()
	dir, err := provider2.GetProviderDir(deleteTestContext, deleteTestProvider)
	require.NoError(t, err)
	if exists {
		require.DirExists(t, dir)
	} else {
		require.NoDirExists(t, dir)
	}
	stored, err := config.LoadConfig(deleteTestContext, "")
	require.NoError(t, err)
	require.Equal(t, exists, stored.Current().Providers[deleteTestProvider] != nil)
	require.Equal(t, defaultProvider, stored.Current().DefaultProvider)
}

func TestDeleteProviderBlockedByReferences(t *testing.T) {
	const platformMessage = `cannot delete provider "target", because it is connected to ` +
		`Platform instance "example.com"`
	tests := []struct {
		name      string
		platform  bool
		workspace bool
		message   string
	}{
		{"platform", true, false, platformMessage},
		{"workspace", false, true, `because workspace "workspace-one" is still using it`},
		{"platform precedes workspace", true, true, platformMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := setupDeleteProvider(t, deleteTestProvider, true)
			if tt.platform {
				addDeletePlatform(t, deleteTestProvider)
			}
			if tt.workspace {
				addDeleteWorkspace(t, deleteTestProvider)
			}
			err := DeleteProvider(context.Background(), cfg, deleteTestProvider, DeleteOptions{})
			require.ErrorContains(t, err, tt.message)
			if !tt.platform {
				require.ErrorContains(t, err,
					`Delete the workspace "workspace-one" before deleting the provider`)
			}
			assertDeleteState(t, true, deleteTestProvider)
		})
	}
}

func TestDeleteProviderUnblocked(t *testing.T) {
	tests := []struct {
		name            string
		defaultProvider string
		otherReferences bool
		force           bool
		wantDefault     string
	}{
		{"default cleared", deleteTestProvider, false, false, ""},
		{"other default preserved", "other", false, false, "other"},
		{"other references", deleteTestProvider, true, false, ""},
		{"force with references", deleteTestProvider, false, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := setupDeleteProvider(t, tt.defaultProvider, true)
			if tt.otherReferences {
				addDeletePlatform(t, "other")
				addDeleteWorkspace(t, "other")
			}
			if tt.force {
				addDeletePlatform(t, deleteTestProvider)
				addDeleteWorkspace(t, deleteTestProvider)
			}
			require.NoError(t, DeleteProvider(
				context.Background(), cfg, deleteTestProvider, DeleteOptions{Force: tt.force},
			))
			assertDeleteState(t, false, tt.wantDefault)
		})
	}
}

func TestDeleteProviderMissingDirectory(t *testing.T) {
	tests := []struct {
		name   string
		ignore bool
	}{{"error", false}, {"ignored", true}}
	for _, tt := range tests {
		ignore := tt.ignore
		t.Run(tt.name, func(t *testing.T) {
			cfg := setupDeleteProvider(t, deleteTestProvider, false)
			err := DeleteProvider(
				context.Background(),
				cfg,
				deleteTestProvider,
				DeleteOptions{IgnoreNotFound: ignore},
			)
			if ignore {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, `provider "target" does not exist`)
			}
			assertDeleteState(t, false, "")
		})
	}
}

func TestDeleteProviderSkipsCorruptPlatformInstance(t *testing.T) {
	cfg := setupDeleteProvider(t, deleteTestProvider, true)
	dir, err := provider2.GetPlatformInstancesDir(deleteTestContext)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "broken"), 0o750))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "broken", provider2.PlatformInstanceConfigFile), []byte("{"), 0o600,
	))
	err = DeleteProvider(context.Background(), cfg, deleteTestProvider, DeleteOptions{})
	require.NoError(t, err)
	assertDeleteState(t, false, "")
}

func TestDeleteProviderReportsUnreadablePlatformInstances(t *testing.T) {
	cfg := setupDeleteProvider(t, deleteTestProvider, true)
	dir, err := provider2.GetPlatformInstancesDir(deleteTestContext)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o750))
	require.NoError(t, os.WriteFile(dir, []byte("x"), 0o600))
	err = DeleteProvider(context.Background(), cfg, deleteTestProvider, DeleteOptions{})
	require.ErrorContains(t, err, "list platform instances: ")
	assertDeleteState(t, true, deleteTestProvider)
}

func TestDeleteProviderIgnoresPlatformWorkspaces(t *testing.T) {
	cfg := setupDeleteProvider(t, deleteTestProvider, true)
	addDeletePlatformWorkspace(t, deleteTestProvider)
	require.NoError(t, DeleteProvider(
		context.Background(), cfg, deleteTestProvider, DeleteOptions{},
	))
	assertDeleteState(t, false, "")
	dir, err := provider2.GetWorkspaceDir(deleteTestContext, "platform-one")
	require.NoError(t, err)
	require.DirExists(t, dir)
}

func TestDeleteProviderReturnsWorkspaceListError(t *testing.T) {
	cfg := setupDeleteProvider(t, deleteTestProvider, true)
	dir, err := provider2.GetWorkspacesDir(deleteTestContext)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o750))
	require.NoError(t, os.WriteFile(dir, []byte("x"), 0o600))
	err = DeleteProvider(context.Background(), cfg, deleteTestProvider, DeleteOptions{})
	require.IsType(t, &fs.PathError{}, err)
	assertDeleteState(t, true, deleteTestProvider)
}

func TestDeleteCmdHasRmAlias(t *testing.T) {
	cmd := NewDeleteCmd(&flags.GlobalFlags{})
	found := slices.Contains(cmd.Aliases, "rm")
	if !found {
		t.Fatal("provider delete should expose 'rm' alias")
	}
}
