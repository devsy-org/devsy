package trust

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repository = "https://github.com/acme/app"

func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvHome, filepath.Join(home, "devsy"))
}

func TestRepositoryKeyDropsCredentialsAndSuffix(t *testing.T) {
	want := repository
	for _, source := range []string{
		repository,
		repository + ".git",
		"https://user:secret@GitHub.com/acme/app",
		"github.com/acme/app@main",
	} {
		assert.Equal(t, want, KeyFor(source), source)
	}
}

func TestPullRequestIsTrustedSeparately(t *testing.T) {
	repository := KeyFor(repository)
	pullRequest := KeyFor("github.com/acme/app@pull/12/head")

	assert.NotEqual(t, repository, pullRequest)
	assert.Equal(t, pullRequest, KeyFor(pullRequest))
}

func TestStoreRemembersAndForgets(t *testing.T) {
	isolate(t)
	store, err := Open()
	require.NoError(t, err)
	folder := t.TempDir()

	require.NoError(t, store.Add(KeyFor(folder)))
	require.NoError(t, store.Add(KeyFor(folder)))
	sources, err := store.List()
	require.NoError(t, err)
	assert.Equal(t, []string{KeyFor(folder)}, sources)

	removed, err := store.Remove(KeyFor(folder))
	require.NoError(t, err)
	assert.True(t, removed)
	removed, err = store.Remove(KeyFor(folder))
	require.NoError(t, err)
	assert.False(t, removed)
}

func TestMode(t *testing.T) {
	isolate(t)
	source := provider.WorkspaceSource{GitRepository: repository}
	other := provider.WorkspaceSource{GitRepository: "https://github.com/acme/other"}
	store, err := Open()
	require.NoError(t, err)
	require.NoError(t, store.Add(Key(source)))

	for _, test := range []struct {
		name, requested, setting string
		source                   provider.WorkspaceSource
		want                     string
	}{
		{name: "default", source: other, want: Ask},
		{name: "setting ask", setting: Ask, source: other, want: Ask},
		{name: "setting always", setting: Always, source: other, want: ""},
		{name: "requested ask", requested: Ask, source: other, want: Ask},
		{name: "requested ask beats always", requested: Ask, setting: Always, source: other, want: Ask},
		{name: "granted", requested: Granted, setting: Ask, source: other, want: ""},
		{name: "trusted source", requested: Ask, source: source, want: ""},
	} {
		assert.Equal(t, test.want, Mode(test.requested, test.setting, test.source), test.name)
	}
}

func TestStartedWorkspacesAreTrustedOnUpgrade(t *testing.T) {
	isolate(t)
	store, err := Open()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		store.path,
		[]byte(
			`{"sources":["https://github.com/acme/known"],"blocked":["https://github.com/acme/blocked"]}`,
		),
		0o600,
	))
	for id, result := range map[string]*config2.Result{
		"old": {}, "blocked": {}, "never": nil, "failed": {Error: "start failed"},
	} {
		workspace := &provider.Workspace{
			ID:      id,
			Context: "default",
			Source:  provider.WorkspaceSource{GitRepository: "https://github.com/acme/" + id},
		}
		require.NoError(t, provider.SaveWorkspaceConfig(workspace))
		if result != nil {
			require.NoError(t, provider.SaveWorkspaceResult(workspace, result))
		}
	}

	sources, err := store.List()
	require.NoError(t, err)
	assert.Equal(
		t,
		[]string{"https://github.com/acme/known", "https://github.com/acme/old"},
		sources,
	)

	key := "https://github.com/acme/old"
	removed, err := store.Remove(key)
	require.NoError(t, err)
	require.True(t, removed)
	assert.Equal(t, Ask, Mode("", "", provider.WorkspaceSource{GitRepository: key}))
}

func TestEverySourceKindCanBeTrustedByName(t *testing.T) {
	for _, source := range []provider.WorkspaceSource{
		{GitRepository: repository},
		{LocalFolder: t.TempDir()},
		{Image: "ubuntu:24.04"},
		{Container: "abc123"},
		{Snapshot: "ghcr.io/acme/snapshots:one"},
	} {
		key := Key(source)

		assert.NotEmpty(t, key)
		assert.Equal(t, key, KeyFor(key))
	}
}

func TestDeclinedSourceStaysDeclined(t *testing.T) {
	isolate(t)
	source := provider.WorkspaceSource{GitRepository: repository}
	store, err := Open()
	require.NoError(t, err)
	require.NoError(t, store.Block(Key(source)))

	for _, setting := range []string{"", Ask, Always} {
		assert.Equal(t, Ask, Mode("", setting, source), setting)
	}
	require.NoError(t, store.Add(Key(source)))
	assert.Empty(t, Mode("", "", source))

	removed, err := store.Remove(Key(source))
	require.NoError(t, err)
	assert.True(t, removed)
	assert.Equal(t, Ask, Mode("", "", source))
}

func TestUnreadableListStops(t *testing.T) {
	isolate(t)
	store, err := Open()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(store.path), 0o700))
	require.NoError(t, os.WriteFile(store.path, []byte("{"), 0o600))

	assert.Equal(t, Ask, Mode("", "", provider.WorkspaceSource{GitRepository: repository}))
}
