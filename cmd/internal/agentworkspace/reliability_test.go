package agentworkspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeWork(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	path := filepath.Join(dir, "uncommitted.txt")
	require.NoError(t, os.WriteFile(path, []byte("work"), 0o600))
	return path
}

func TestResetKeepsTheFilesWhenTheCloneFails(t *testing.T) {
	content := filepath.Join(t.TempDir(), "content")
	work := writeWork(t, content)
	info := &provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{Source: provider.WorkspaceSource{
			GitRepository: filepath.Join(t.TempDir(), "missing"),
		}},
		ContentFolder: content,
	}
	info.Agent.Local = "true"
	info.CLIOptions.Reset = true

	err := prepareGitWorkspace(context.Background(), prepareGitWorkspaceParams{
		workspaceInfo: info,
		exists:        true,
		logger:        workspaceTestLogger{},
	})

	require.ErrorContains(t, err, "files were kept")
	assert.FileExists(t, work)
}

func replacedWorkspace(origin, content, repo string) *provider.AgentWorkspaceInfo {
	return &provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{
			ID:     "ws",
			Source: provider.WorkspaceSource{GitRepository: repo},
		},
		ContentFolder: content,
		Origin:        origin,
	}
}

func TestReplacingAWorkspaceReusesFilesFromTheSameSource(t *testing.T) {
	contextDir := t.TempDir()
	origin := filepath.Join(contextDir, "workspaces", "ws")
	content := filepath.Join(origin, "content")
	work := writeWork(t, content)
	old := replacedWorkspace(origin, content, "https://example.com/repo")

	require.NoError(t, removeReplacedFolder(old, old))

	assert.FileExists(t, work)
	assert.NoDirExists(t, filepath.Join(contextDir, replacedWorkspacesDir))
}

func TestReplacingAWorkspaceSetsAsideFilesFromAnotherSource(t *testing.T) {
	contextDir := t.TempDir()
	origin := filepath.Join(contextDir, "workspaces", "ws", "agent")
	content := filepath.Join(contextDir, "contents", "ws")
	writeWork(t, content)

	require.NoError(t, removeReplacedFolder(
		replacedWorkspace(origin, content, "https://example.com/repo"),
		replacedWorkspace(origin, content, "https://example.com/other"),
	))

	kept, err := filepath.Glob(
		filepath.Join(contextDir, replacedWorkspacesDir, "ws-*", "content", "uncommitted.txt"),
	)
	require.NoError(t, err)
	assert.Len(t, kept, 1)
	assert.NoDirExists(t, content)
}

func TestReplacingAWorkspaceLeavesTheUsersOwnFolder(t *testing.T) {
	local := t.TempDir()
	work := writeWork(t, local)
	old := replacedWorkspace(filepath.Join(t.TempDir(), "workspaces", "ws"), local, "")
	old.Workspace.Source.LocalFolder = local

	require.NoError(t, removeReplacedFolder(old, old))
	assert.FileExists(t, work)
}

func gitContentInfo(content string) *provider.AgentWorkspaceInfo {
	return &provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{Source: provider.WorkspaceSource{
			GitRepository: "https://example.com/repo",
		}},
		ContentFolder: content,
	}
}

func TestAnInterruptedCloneIsNotReused(t *testing.T) {
	content := filepath.Join(t.TempDir(), "content")
	partial := writeWork(t, content)
	require.NoError(t, os.WriteFile(cloneMarkerPath(content), nil, 0o600))

	state, err := initContentFolder(context.Background(), gitContentInfo(content))

	require.NoError(t, err)
	assert.False(t, state.skipSource)
	assert.NoFileExists(t, partial)
	assert.NoFileExists(t, cloneMarkerPath(content))
}

func TestAnInterruptedResetRestoresTheOldFiles(t *testing.T) {
	content := filepath.Join(t.TempDir(), "content")
	writeWork(t, beforeResetPath(content))
	writeWork(t, content)
	require.NoError(t, os.Remove(filepath.Join(content, "uncommitted.txt")))
	require.NoError(t, os.WriteFile(cloneMarkerPath(content), nil, 0o600))

	state, err := initContentFolder(context.Background(), gitContentInfo(content))

	require.NoError(t, err)
	assert.True(t, state.skipSource)
	assert.FileExists(t, filepath.Join(content, "uncommitted.txt"))
}
