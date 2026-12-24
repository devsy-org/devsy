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

func TestReplacedWorkspaceFilesAreKept(t *testing.T) {
	contextDir := t.TempDir()
	origin := filepath.Join(contextDir, "workspaces", "ws")
	content := filepath.Join(origin, "content")
	writeWork(t, content)
	info := &provider.AgentWorkspaceInfo{
		Workspace:     &provider.Workspace{ID: "ws"},
		ContentFolder: content,
		Origin:        origin,
	}

	require.NoError(t, keepReplacedContent(info))

	kept, err := filepath.Glob(
		filepath.Join(contextDir, "replaced-workspaces", "ws-*", "content", "uncommitted.txt"),
	)
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

func TestReplacingAWorkspaceLeavesTheUsersOwnFolder(t *testing.T) {
	local := t.TempDir()
	work := writeWork(t, local)
	info := &provider.AgentWorkspaceInfo{
		Workspace:     &provider.Workspace{Source: provider.WorkspaceSource{LocalFolder: local}},
		ContentFolder: local,
		Origin:        filepath.Join(t.TempDir(), "workspaces", "ws"),
	}

	require.NoError(t, keepReplacedContent(info))
	assert.FileExists(t, work)
}
