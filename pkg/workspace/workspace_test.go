package workspace

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/ssh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testProjectPath       = "/home/user/project"
	testProviderName      = "test-provider"
	testWorkspaceID       = "project"
	testDevContainerImage = "ghcr.io/example/image:latest"
	testDevContainerPath  = ".devcontainer/devcontainer.json"
)

func TestValidateID(t *testing.T) {
	cases := []struct {
		name      string
		desiredID string
		wantErr   bool
	}{
		{name: "empty is always valid", desiredID: "", wantErr: false},
		{name: "lowercase letters, digits and dashes", desiredID: "my-workspace-1", wantErr: false},
		{
			name:      "max length is allowed",
			desiredID: strings.Repeat("a", maxWorkspaceIDLength),
			wantErr:   false,
		},
		{name: "uppercase is rejected", desiredID: "MyWorkspace", wantErr: true},
		{name: "spaces are rejected", desiredID: "my workspace", wantErr: true},
		{name: "underscores are rejected", desiredID: "my_workspace", wantErr: true},
		{
			name:      "too long is rejected",
			desiredID: strings.Repeat("a", maxWorkspaceIDLength+1),
			wantErr:   true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateID(c.desiredID)
			if c.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateID_InvalidCharsCheckedBeforeLength(t *testing.T) {
	// An over-length id that also contains invalid characters should report the
	// character rule first, matching the historical ordering.
	err := ValidateID(strings.Repeat("A", maxWorkspaceIDLength+1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lowercase letters")
}

func TestEnsureWorkspaceID(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		workspaceID string
		want        string
	}{
		{name: "no args and no id yields empty", args: nil, workspaceID: "", want: ""},
		{
			name:        "explicit id passes through",
			args:        nil,
			workspaceID: "explicit-ws",
			want:        "explicit-ws",
		},
		{
			name:        "explicit id wins over args",
			args:        []string{"github.com/foo/bar"},
			workspaceID: "keep",
			want:        "keep",
		},
		{
			name:        "derives id from first arg",
			args:        []string{"github.com/foo/Bar"},
			workspaceID: "",
			want:        ToID("github.com/foo/Bar"),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, ensureWorkspaceID(c.args, c.workspaceID))
		})
	}
}

func TestResolveWorkspaceSource_ExplicitSourceWins(t *testing.T) {
	src := &providerpkg.WorkspaceSource{Image: "ubuntu:22.04"}
	got, picture := resolveWorkspaceSource(context.Background(), resolveWorkspaceConfigParams{
		source: src,
		// deliberately set fields that must be ignored when an explicit source is present
		name:        "github.com/foo/bar",
		isLocalPath: true,
	})
	assert.Equal(t, *src, got)
	assert.Empty(t, picture)
}

func TestResolveWorkspaceSource_LocalFolder(t *testing.T) {
	got, picture := resolveWorkspaceSource(context.Background(), resolveWorkspaceConfigParams{
		name:        testProjectPath,
		isLocalPath: true,
	})
	assert.Equal(t, providerpkg.WorkspaceSource{LocalFolder: testProjectPath}, got)
	assert.Empty(t, picture)
}

func TestGitWorkspaceSource_MapsInfoFields(t *testing.T) {
	info := &git.GitInfo{
		Repository: "https://github.com/foo/bar",
		Branch:     "main",
		Commit:     "abc123",
		SubPath:    "sub/dir",
	}

	src := gitWorkspaceSource(info, info.Repository)

	assert.Equal(t, "https://github.com/foo/bar", src.GitRepository)
	assert.Equal(t, "main", src.GitBranch)
	assert.Equal(t, "abc123", src.GitCommit)
	assert.Equal(t, "sub/dir", src.GitSubPath)
	assert.Empty(t, src.GitPRReference)
}

func TestGitWorkspaceSource_RepositoryOverride(t *testing.T) {
	info := &git.GitInfo{PR: "pr/42"}

	src := gitWorkspaceSource(info, cmp.Or(info.Repository, "raw-name"))

	assert.Equal(
		t,
		"raw-name",
		src.GitRepository,
		"empty info.Repository should fall back to the raw name",
	)
	assert.Equal(t, "pr/42", src.GitPRReference)
}

func TestResolveWorkspaceConfig_LocalFolderMetadata(t *testing.T) {
	provider := &ProviderWithOptions{Config: &providerpkg.ProviderConfig{Name: testProviderName}}
	devsyConfig := &config.Config{DefaultContext: testDefaultContext}

	ws := resolveWorkspaceConfig(
		context.Background(),
		provider,
		devsyConfig,
		resolveWorkspaceConfigParams{
			name:                 testProjectPath,
			workspaceID:          testWorkspaceID,
			isLocalPath:          true,
			uid:                  "fixed-uid",
			sshConfigPath:        "/tmp/ssh_config",
			sshConfigIncludePath: "/tmp/ssh_include",
		},
	)

	assert.Equal(t, testWorkspaceID, ws.ID)
	assert.Equal(t, "fixed-uid", ws.UID, "explicitly provided uid should be preserved")
	assert.Equal(t, testDefaultContext, ws.Context)
	assert.Equal(t, testProviderName, ws.Provider.Name)
	assert.Equal(t, testProjectPath, ws.Source.LocalFolder)
	assert.Equal(t, "/tmp/ssh_config", ws.SSHConfigPath)
	assert.Equal(t, "/tmp/ssh_include", ws.SSHConfigIncludePath)
	assert.Equal(t, ws.CreationTimestamp, ws.LastUsedTimestamp,
		"creation and last-used timestamps should match on a fresh workspace")
}

func TestDeleteWorkspaceFindsRelativeSSHConfigFromAnotherDirectory(t *testing.T) {
	devsyConfig := setupRelativeSSHWorkspace(t)
	for _, tc := range []struct{ name, include string }{
		{name: "main-config"},
		{name: "included-config", include: "workspace hosts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			t.Chdir(project)
			params := ResolveParams{
				Args:                 []string{project},
				DesiredID:            tc.name,
				SSHConfigPath:        "custom config",
				SSHConfigIncludePath: tc.include,
			}
			_, err := resolveWorkspace(t.Context(), devsyConfig, params)
			require.NoError(t, err)
			ws, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, tc.name)
			require.NoError(t, err)
			owner, err := ssh.NewOwner(ws.Context, ws.UID)
			require.NoError(t, err)
			require.NoError(t, ssh.ConfigureSSHConfig(ssh.SSHConfigParams{
				SSHConfigPath:        params.SSHConfigPath,
				SSHConfigIncludePath: params.SSHConfigIncludePath,
				Context:              ws.Context,
				Workspace:            ws.ID,
				Owner:                owner,
				User:                 "dev",
			}))

			t.Chdir(t.TempDir())
			require.NoError(t, clientimplementation.DeleteWorkspaceFolder(
				clientimplementation.DeleteWorkspaceFolderParams{
					Context:              ws.Context,
					WorkspaceID:          ws.ID,
					SSHConfigPath:        ws.SSHConfigPath,
					SSHConfigIncludePath: ws.SSHConfigIncludePath,
				},
			))
			target := filepath.Join(project, cmp.Or(tc.include, params.SSHConfigPath))
			got, err := os.ReadFile(filepath.Clean(target))
			require.NoError(t, err)
			assert.NotContains(t, string(got), "Host "+ws.ID+config.SSHHostSuffix)
		})
	}
}

func setupRelativeSSHWorkspace(t *testing.T) *config.Config {
	t.Helper()
	setupTestPathManager(t)
	t.Setenv(config.EnvHome, t.TempDir())
	provider := &providerpkg.ProviderConfig{
		Name: testProviderName,
		Exec: providerpkg.ProviderCommands{Command: []string{updateNoopCommand}},
	}
	require.NoError(t, providerpkg.SaveProviderConfig(testDefaultContext, provider))
	return &config.Config{
		DefaultContext: testDefaultContext,
		Contexts: map[string]*config.ContextConfig{testDefaultContext: {
			DefaultProvider: testProviderName,
			Providers: map[string]*config.ProviderConfig{
				testProviderName: {Initialized: true},
			},
		}},
	}
}

func TestResolveCreateOnlyRefusesExistingRecordBeforeOverrides(t *testing.T) {
	cfg := setupRelativeSSHWorkspace(t)
	ws := &providerpkg.Workspace{
		ID:      testWorkspaceID,
		Context: testDefaultContext,
		UID:     "first-owner",
	}
	require.NoError(t, providerpkg.SaveWorkspaceConfig(ws))
	params := ResolveParams{
		Args: []string{t.TempDir()}, DesiredID: ws.ID, CreateOnly: true,
		DevContainerImage: testDevContainerImage, ChangeLastUsed: true,
	}
	_, err := Resolve(t.Context(), cfg, params)
	require.ErrorContains(t, err, "already exists")
	saved, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, ws.ID)
	require.NoError(t, err)
	require.Equal(t, ws.UID, saved.UID)
	require.Empty(t, saved.DevContainerImage)
	params.Args = nil
	_, err = Resolve(t.Context(), cfg, params)
	require.ErrorContains(t, err, "explicit ID and source")
}

func TestResolveWorkspaceConfig_GeneratesUIDWhenEmpty(t *testing.T) {
	provider := &ProviderWithOptions{Config: &providerpkg.ProviderConfig{Name: testProviderName}}
	devsyConfig := &config.Config{DefaultContext: testDefaultContext}

	ws := resolveWorkspaceConfig(
		context.Background(),
		provider,
		devsyConfig,
		resolveWorkspaceConfigParams{
			name:        testProjectPath,
			workspaceID: testWorkspaceID,
			isLocalPath: true,
		},
	)
	assert.NotEmpty(t, ws.UID, "a UID should be generated when none is provided")
}

func TestApplyDevContainerOverrides_NoOp(t *testing.T) {
	// With no overrides and no container source, nothing is persisted, so this
	// must not touch the filesystem or error.
	ws := &providerpkg.Workspace{ID: "ws", Context: testDefaultContext}
	require.NoError(t, applyDevContainerOverrides(ws, ResolveParams{}))
	assert.Empty(t, ws.DevContainerImage)
	assert.Empty(t, ws.DevContainerPath)
	assert.Empty(t, ws.DevContainerID)
}

func TestApplyDevContainerOverrides_SetsImageAndPath(t *testing.T) {
	setupTestPathManager(t)

	ws := &providerpkg.Workspace{ID: "ws-overrides", Context: testDefaultContext}
	err := applyDevContainerOverrides(ws, ResolveParams{
		DevContainerImage: testDevContainerImage,
		DevContainerPath:  testDevContainerPath,
	})
	require.NoError(t, err)

	assert.Equal(t, testDevContainerImage, ws.DevContainerImage)
	assert.Equal(t, testDevContainerPath, ws.DevContainerPath)

	// The overrides must have been persisted to disk.
	loaded, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, ws.ID)
	require.NoError(t, err)
	assert.Equal(t, testDevContainerImage, loaded.DevContainerImage)
	assert.Equal(t, testDevContainerPath, loaded.DevContainerPath)
}

func TestApplyDevContainerOverrides_PersistsFeatures(t *testing.T) {
	setupTestPathManager(t)

	features := `{"ghcr.io/acme/features/agent:1":{}}`
	ws := &providerpkg.Workspace{ID: "ws-features", Context: testDefaultContext}
	params := ResolveParams{DevContainerFeatures: features}
	require.NoError(t, applyDevContainerOverrides(ws, params))
	require.NoError(t, applyDevContainerOverrides(ws, ResolveParams{}))

	loaded, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, ws.ID)
	require.NoError(t, err)
	assert.Equal(t, features, loaded.DevContainerFeatures)
}

func TestApplyDevContainerOverrides_PersistsSource(t *testing.T) {
	setupTestPathManager(t)

	ws := &providerpkg.Workspace{ID: "ws-source", Context: testDefaultContext}
	const source = "image:ghcr.io/example/image:latest"
	err := applyDevContainerOverrides(ws, ResolveParams{DevContainerSource: source})
	require.NoError(t, err)

	assert.Equal(t, source, ws.DevContainerSource)

	// The source override must survive a restart, so it has to be persisted.
	loaded, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, ws.ID)
	require.NoError(t, err)
	assert.Equal(t, source, loaded.DevContainerSource)
}

func TestApplyDevContainerOverrides_PersistsIDAndClearsOtherSelectors(t *testing.T) {
	setupTestPathManager(t)

	ws := &providerpkg.Workspace{
		ID:                 "ws-id",
		Context:            testDefaultContext,
		DevContainerPath:   ".devcontainer/old/devcontainer.json",
		DevContainerSource: "image:old",
	}
	require.NoError(t, applyDevContainerOverrides(ws, ResolveParams{DevContainerID: "max"}))

	assert.Equal(t, "max", ws.DevContainerID)
	assert.Empty(t, ws.DevContainerPath)
	assert.Empty(t, ws.DevContainerSource)

	loaded, err := providerpkg.LoadWorkspaceConfig(testDefaultContext, ws.ID)
	require.NoError(t, err)
	assert.Equal(t, "max", loaded.DevContainerID)
	assert.Empty(t, loaded.DevContainerPath)
	assert.Empty(t, loaded.DevContainerSource)
}

func TestApplyDevContainerOverrides_SelectorReplacement(t *testing.T) {
	ws := &providerpkg.Workspace{DevContainerID: "max"}

	changed := applyDevContainerFields(ws, ResolveParams{DevContainerPath: testDevContainerPath})
	assert.True(t, changed)
	assert.Empty(t, ws.DevContainerID)
	assert.Equal(t, testDevContainerPath, ws.DevContainerPath)
	assert.Empty(t, ws.DevContainerSource)

	changed = applyDevContainerFields(ws, ResolveParams{DevContainerSource: "image:python"})
	assert.True(t, changed)
	assert.Empty(t, ws.DevContainerID)
	assert.Empty(t, ws.DevContainerPath)
	assert.Equal(t, "image:python", ws.DevContainerSource)
}

func TestLooksLikeLocalPath(t *testing.T) {
	for _, source := range []string{filepath.Join(t.TempDir(), "missing"), ".", "..", "./x", "../x", "~/x", `.\x`, `\x`} {
		assert.True(t, looksLikeLocalPath(source), source)
	}
	for _, source := range []string{
		"github.com/org/repo", "https://github.com/org/repo", "git@github.com:org/repo",
		"ubuntu:latest", "my-workspace", ".devcontainer-repo",
	} {
		assert.False(t, looksLikeLocalPath(source), source)
	}
}
