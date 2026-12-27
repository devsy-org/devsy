package restricted

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bindMount = "bind"

func TestCheckSettings(t *testing.T) {
	workspace := t.TempDir()
	require.NoError(t, os.Symlink("/etc", filepath.Join(workspace, "escape")))
	yes, mount := true, "type=bind,source=/,target=/host"
	base := func() *config.DevContainerConfig {
		conf := &config.DevContainerConfig{}
		conf.Origin = filepath.Join(workspace, ".devcontainer", "devcontainer.json")
		return conf
	}
	scope := Scope{WorkspaceFolder: workspace, DevContainerID: "abc123"}
	refused := map[string]func(*config.DevContainerConfig){
		"initializeCommand": func(c *config.DevContainerConfig) {
			c.InitializeCommand = types.LifecycleHook{"": []string{"id"}}
		},
		"compose":        func(c *config.DevContainerConfig) { c.DockerComposeFile = []string{"c.yml"} },
		"runArgs":        func(c *config.DevContainerConfig) { c.RunArgs = []string{"--network=host"} },
		"workspaceMount": func(c *config.DevContainerConfig) { c.WorkspaceMount = &mount },
		"privileged":     func(c *config.DevContainerConfig) { c.Privileged = &yes },
		"capability":     func(c *config.DevContainerConfig) { c.CapAdd = []string{"SYS_ADMIN"} },
		"securityOpt":    func(c *config.DevContainerConfig) { c.SecurityOpt = []string{"apparmor=unconfined"} },
		"bind mount": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{
				{Type: bindMount, Source: "/var/run/docker.sock", Target: "/s"},
			}
		},
		"volume with a host path": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{{Type: volumeMount, Source: "/etc", Target: "/s"}}
		},
		"volume options": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{
				{Type: volumeMount, Target: "/s", Other: []string{"volume-opt=device=/"}},
			}
		},
		"volume of another workspace": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{{Type: volumeMount, Source: "other-cache", Target: "/s"}}
		},
		"published port": func(c *config.DevContainerConfig) { c.AppPort = []string{"8080:80"} },
		"context outside": func(c *config.DevContainerConfig) {
			c.Build = &config.ConfigBuildOptions{Context: "../.."}
		},
		"linked context": func(c *config.DevContainerConfig) {
			c.Build = &config.ConfigBuildOptions{Context: "../escape"}
		},
		"feature outside": func(c *config.DevContainerConfig) { c.Features = map[string]any{"../../f": nil} },
	}
	for name, change := range refused {
		t.Run(name, func(t *testing.T) {
			conf := base()
			change(conf)
			assert.ErrorIs(t, checkSettings(conf, scope), ErrHostAccess)
		})
	}
}

func TestCheckSettingsAllows(t *testing.T) {
	workspace := t.TempDir()
	scope := Scope{WorkspaceFolder: workspace, DevContainerID: "abc123"}
	allowed := &config.DevContainerConfig{}
	allowed.Origin = filepath.Join(workspace, ".devcontainer", "devcontainer.json")
	allowed.CapAdd = []string{"SYS_PTRACE"}
	allowed.SecurityOpt = []string{"seccomp=unconfined"}
	allowed.Mounts = []*config.Mount{
		{Type: volumeMount, Source: "cache-abc123", Target: "/cache"},
	}
	allowed.AppPort = []string{"3000", "127.0.0.1:8080:80"}
	allowed.Build = &config.ConfigBuildOptions{Context: "..", Dockerfile: "Dockerfile"}
	assert.NoError(t, checkSettings(allowed, scope))
}

func TestCheckMergedRefusesImageMetadata(t *testing.T) {
	yes := true
	merged := &config.MergedDevContainerConfig{}
	merged.Privileged = &yes

	require.ErrorIs(t, CheckMerged(merged, nil, ""), ErrHostAccess)
}

func TestCheckSettingsMountOptions(t *testing.T) {
	check := func(option string) error {
		conf := &config.DevContainerConfig{}
		conf.Mounts = []*config.Mount{{Type: "volume", Target: "/data", Other: []string{option}}}
		return checkSettings(conf, Scope{WorkspaceFolder: t.TempDir()})
	}
	for _, option := range []string{
		"readonly", "RO", "consistency=cached", "volume-nocopy=true", "nocopy",
		"tmpfs-size=1m", "tmpfs-mode=1777",
	} {
		require.NoError(t, check(option), option)
	}
	for _, option := range []string{"", "unknown", "Unknown=1", " readonly", "readonly "} {
		assert.ErrorIs(t, check(option), ErrHostAccess, option)
	}
}
