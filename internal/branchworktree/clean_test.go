package branchworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingExecutor struct{}

func (failingExecutor) Exec(context.Context, string, batch.Streams) error {
	return errors.New("unreachable")
}

func TestAgentTaskReasonKeepsWorkspaceWhenUnchecked(t *testing.T) {
	assert.Equal(t, "its agent tasks could not be checked",
		agentTaskReason(context.Background(), failingExecutor{}, "workspace"))
}

func TestContainsPath(t *testing.T) {
	folder := t.TempDir()
	child := filepath.Join(folder, "service")
	require.NoError(t, os.Mkdir(child, 0o750))
	assert.True(t, containsPath(folder, folder))
	assert.True(t, containsPath(folder, child))
	assert.False(t, containsPath(child, folder))
	assert.False(t, containsPath(folder, t.TempDir()))
}

func TestMountsFolderNeedsContainerFolderInsideMount(t *testing.T) {
	folder := t.TempDir()
	for inside, want := range map[string]bool{
		"/src": true, "/src/package": true, "/app": false, "/src-other": false,
	} {
		result := &devcontainerconfig.Result{
			MergedConfig: &devcontainerconfig.MergedDevContainerConfig{},
			SubstitutionContext: &devcontainerconfig.SubstitutionContext{
				ContainerWorkspaceFolder: inside,
				WorkspaceMount:           "type=bind,source=" + folder + ",target=/src",
			},
		}
		assert.Equal(t, want, mountsFolder(result, folder), inside)
	}
}
