package snapshot

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRestoreTarget(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	require.NoError(t, provider.SaveWorkspaceConfig(&provider.Workspace{
		ID:      "taken",
		Context: config.DefaultContext,
		Source:  provider.WorkspaceSource{Snapshot: testSnapshotRef},
	}))

	require.NoError(t, checkRestoreTarget(config.DefaultContext, "free", testSnapshotRef))
	require.NoError(t, checkRestoreTarget(config.DefaultContext, "taken", testSnapshotRef))
	assert.ErrorContains(
		t,
		checkRestoreTarget(config.DefaultContext, "taken", testSnapshotRef+"-other"),
		"already exists",
	)
}
