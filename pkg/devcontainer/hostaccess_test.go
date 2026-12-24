package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRestrictedSettings(t *testing.T) {
	workspace := t.TempDir()
	require.NoError(t, os.Symlink("/etc", filepath.Join(workspace, "escape")))
	yes, mount := true, "type=bind,source=/,target=/host"
	base := func() *config.DevContainerConfig {
		conf := &config.DevContainerConfig{}
		conf.Origin = filepath.Join(workspace, ".devcontainer", "devcontainer.json")
		return conf
	}
	scope := restrictedScope{workspaceFolder: workspace, devContainerID: "abc123"}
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
				{Type: mountTypeBind, Source: "/var/run/docker.sock", Target: "/s"},
			}
		},
		"volume with a host path": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{{Type: mountTypeVolume, Source: "/etc", Target: "/s"}}
		},
		"volume options": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{
				{Type: mountTypeVolume, Target: "/s", Other: []string{"volume-opt=device=/"}},
			}
		},
		"volume of another workspace": func(c *config.DevContainerConfig) {
			c.Mounts = []*config.Mount{{Type: mountTypeVolume, Source: "other-cache", Target: "/s"}}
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
			assert.ErrorIs(t, checkRestrictedSettings(conf, scope), ErrHostAccess)
		})
	}
}

func TestCheckRestrictedSettingsAllows(t *testing.T) {
	workspace := t.TempDir()
	scope := restrictedScope{workspaceFolder: workspace, devContainerID: "abc123"}
	allowed := &config.DevContainerConfig{}
	allowed.Origin = filepath.Join(workspace, ".devcontainer", "devcontainer.json")
	allowed.CapAdd = []string{"SYS_PTRACE"}
	allowed.SecurityOpt = []string{"seccomp=unconfined"}
	allowed.Mounts = []*config.Mount{
		{Type: mountTypeVolume, Source: "cache-abc123", Target: "/cache"},
	}
	allowed.AppPort = []string{"3000", "127.0.0.1:8080:80"}
	allowed.Build = &config.ConfigBuildOptions{Context: "..", Dockerfile: structuralDockerfile}
	assert.NoError(t, checkRestrictedSettings(allowed, scope))
}

func TestCheckRestrictedMergedOnlyWhenRequested(t *testing.T) {
	yes := true
	merged := &config.MergedDevContainerConfig{}
	merged.Privileged = &yes

	restricted := provider.CLIOptions{RestrictHostAccess: true}

	require.NoError(t, checkRestrictedMerged(UpOptions{}, merged, nil, ""))
	assert.ErrorIs(t, checkRestrictedMerged(
		UpOptions{CLIOptions: restricted}, merged, nil, "",
	), ErrHostAccess)
}
