package config

import (
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

const readTestMountType = "volume"

func TestConfigReadMergesImageAndProjectSettings(t *testing.T) {
	details := &devcconfig.ContainerDetails{Config: devcconfig.ContainerDetailsConfig{
		Labels: map[string]string{metadata.ImageMetadataLabel: `[
			{"containerEnv":{"BASE":"yes","MODE":"base"},"remoteEnv":{"LANG":"C"},"capAdd":["SYS_PTRACE"]},
			{"containerEnv":{"MODE":"project"},"remoteEnv":{"LANG":null}}
		]`},
	}}
	source, err := configFromContainerDetails(details)
	require.NoError(t, err)
	require.NotContains(t, source.config.ContainerEnv, "BASE")
	merged, err := buildMergedConfig(source)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"BASE": "yes", "MODE": "project"}, merged.ContainerEnv)
	require.Contains(t, merged.RemoteEnv, "LANG")
	require.Nil(t, merged.RemoteEnv["LANG"])
	require.Equal(t, []string{"SYS_PTRACE"}, merged.CapAdd)
}

func TestConfigReadContainerMountPrecedence(t *testing.T) {
	t.Parallel()
	details := &devcconfig.ContainerDetails{Config: devcconfig.ContainerDetailsConfig{
		Labels: map[string]string{metadata.ImageMetadataLabel: `[
			{"mounts":["type=volume,source=image-cache,target=/cache"]},
			{"mounts":["type=volume,source=feature-cache,target=/cache",
				"type=volume,source=feature-tools,target=/tools"]},
			{"mounts":["type=volume,source=project-cache,target=/cache"]}
		]`},
	}}
	source, err := configFromContainerDetails(details)
	require.NoError(t, err)
	merged, err := buildMergedConfig(source)
	require.NoError(t, err)
	require.ElementsMatch(t, []*devcconfig.Mount{
		{Type: readTestMountType, Source: "project-cache", Target: "/cache"},
		{Type: readTestMountType, Source: "feature-tools", Target: "/tools"},
	}, merged.Mounts)
}

func TestConfigReadContainerUsesSavedOverlayMounts(t *testing.T) {
	t.Parallel()
	details := &devcconfig.ContainerDetails{Config: devcconfig.ContainerDetailsConfig{
		Labels: map[string]string{metadata.ImageMetadataLabel: `[
			{"devsyOverlay":true,"remoteUser":"overlay-user",
				"mounts":["type=volume,source=overlay-cache,target=/cache"]},
			{"remoteUser":"project-user","mounts":["type=volume,source=project-cache,target=/cache"]}
		]`},
	}}
	source, err := configFromContainerDetails(details)
	require.NoError(t, err)
	merged, err := buildMergedConfig(source)
	require.NoError(t, err)
	require.Equal(t, []*devcconfig.Mount{
		{Type: readTestMountType, Source: "overlay-cache", Target: "/cache"},
	}, merged.Mounts)
	require.Equal(t, "project-user", merged.RemoteUser)
}
