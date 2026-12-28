//go:build !windows

package agentcontainer

import (
	"os"
	"os/user"
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestPostAttachUsesContainerEnv(t *testing.T) {
	t.Setenv("APP_IMAGE_HOME", "/opt/app")
	current, err := user.Current()
	require.NoError(t, err)
	dir := t.TempDir()
	info := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			RemoteUser:   current.Username,
			UserEnvProbe: string(config.NoneProbe),
			RemoteEnv: map[string]*string{
				"APP_CONFIG": new("${containerEnv:APP_IMAGE_HOME}/config"),
			},
			PostAttachCommands: []types.LifecycleHook{{
				"": {`printf '%s' "$APP_CONFIG" > config-path`},
			}},
		},
		ContainerDetails:    &config.ContainerDetails{},
		SubstitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: dir},
	}
	payload, err := compressSetupInfo(info)
	require.NoError(t, err)
	cmd := PostAttachCmd{SetupInfo: payload}
	require.NoError(t, cmd.Run(t.Context()))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	got, err := root.ReadFile("config-path")
	require.NoError(t, err)
	require.Equal(t, "/opt/app/config", string(got))
}
