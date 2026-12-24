//go:build !windows

package agentcontainer

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInterruptedSnapshotRestoreRunsAgain(t *testing.T) {
	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "half.txt"), nil, 0o600))
	assert.True(t, skipSnapshotRestore(target))

	require.NoError(t, markRestoreUnfinished(filepath.Join(target, unfinishedRestoreMarker)))

	assert.False(t, skipSnapshotRestore(target))
}

func TestRebuildKeepsARepositoryClonedInsideTheContainer(t *testing.T) {
	folder := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(folder, ".git"), 0o750))
	work := filepath.Join(folder, "uncommitted.txt")
	require.NoError(t, os.WriteFile(work, []byte("work"), 0o600))
	info := &provider2.ContainerWorkspaceInfo{
		PullFromInsideContainer: types.StrBool(strconv.FormatBool(true)),
	}
	info.CLIOptions.Recreate = true

	err := (&SetupContainerCmd{}).cloneRepositoryIfNeeded(
		context.Background(),
		info,
		&config.Result{
			SubstitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: folder},
		},
		nil,
	)

	require.NoError(t, err)
	assert.FileExists(t, work)
}
