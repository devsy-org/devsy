package devcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type idleStopMockDriver struct{ *mockDriver }

func (idleStopMockDriver) StopsWithMainProcess() bool { return true }

func TestApplyIdleStop(t *testing.T) {
	compose := &config.MergedDevContainerConfig{}
	compose.DockerComposeFile = []string{structuralComposeFile}
	compose.ShutdownAction = config.ShutdownActionStopCompose
	disabled := &config.MergedDevContainerConfig{}
	disabled.ShutdownAction = config.ShutdownActionNone

	cases := []struct {
		name                        string
		merged                      *config.MergedDevContainerConfig
		dockerless, imageEntrypoint bool
		stopOnIdle                  bool
		timeout                     string
	}{
		{
			name:       "image",
			merged:     &config.MergedDevContainerConfig{},
			stopOnIdle: true,
			timeout:    "10m0s",
		},
		{name: "shutdown none", merged: disabled, stopOnIdle: true},
		{name: "compose", merged: compose},
		{name: "no dockerfile build", merged: &config.MergedDevContainerConfig{}, dockerless: true},
		{
			name:            "image entrypoint",
			merged:          &config.MergedDevContainerConfig{},
			imageEntrypoint: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(idleStopMockDriver{&mockDriver{}})
			r.workspaceConfig.Agent.ContainerTimeout = "10m"
			info := &provider.ContainerWorkspaceInfo{ContainerTimeout: "10m"}

			require.NoError(t, r.applyIdleStop(info, tc.merged, tc.dockerless, tc.imageEntrypoint))

			assert.Equal(t, tc.stopOnIdle, info.StopOnIdle)
			assert.Equal(t, tc.timeout, info.ContainerTimeout)
		})
	}
}
