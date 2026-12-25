package restricted

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
)

func TestHostSettings(t *testing.T) {
	privileged := true
	found := HostSettings(&config.DevContainerConfig{
		InitializeCommand: types.LifecycleHook{"": {"make", "setup"}},
		Privileged:        &privileged,
		CapAdd:            []string{allowedCapabilities[0], "SYS_ADMIN"},
		Mounts: []*config.Mount{
			{Type: "bind", Source: "/home", Target: "/h"},
			{Type: "volume", Source: "cache-${devcontainerId}", Target: "/cache"},
		},
	}, Scope{WorkspaceFolder: t.TempDir()})

	assert.Equal(t, []string{
		"run a command before the container starts: make setup",
		"run the container with full access to this computer (privileged)",
		"give the container the extra system permission SYS_ADMIN",
		"share /home with the container",
	}, found)
}

func TestHostSettingsAllowsOrdinaryDevContainers(t *testing.T) {
	assert.Empty(t, HostSettings(&config.DevContainerConfig{
		CapAdd:      allowedCapabilities,
		SecurityOpt: []string{"seccomp=unconfined"},
	}, Scope{WorkspaceFolder: t.TempDir()}))
}
