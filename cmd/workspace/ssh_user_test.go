package workspace

import (
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const remoteUser = "devcontainer-user"

func TestSSHUserFallsBackToTheSavedRemoteUser(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	ws := &provider.Workspace{
		ID:            "no-entry",
		Context:       config.DefaultContext,
		SSHConfigPath: filepath.Join(t.TempDir(), "config"),
	}

	user, err := sshUser(ws)
	require.NoError(t, err)
	assert.Equal(t, "root", user)

	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	merged := &devcconfig.MergedDevContainerConfig{}
	merged.RemoteUser = remoteUser
	require.NoError(t, provider.SaveWorkspaceResult(ws, &devcconfig.Result{
		MergedConfig: merged,
	}))
	user, err = sshUser(ws)
	require.NoError(t, err)
	assert.Equal(t, remoteUser, user)
}
