package docker

import (
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testImage      = "alpine"
	testCapability = "SYS_PTRACE"
	testDockerfile = "Dockerfile"
	testTarget     = "dev"
)

func wslcRunArgs(t *testing.T, options *driver.RunOptions) ([]string, error) {
	t.Helper()
	runtime, err := docker.RuntimeFromName("wslc")
	require.NoError(t, err)
	helper := &docker.DockerHelper{DockerCommand: "wslc", Runtime: runtime}
	d := &dockerDriver{Docker: helper}
	return d.buildRunArgs(&driver.RunImageDevContainerParams{
		WorkspaceID:  "ws",
		Options:      options,
		ParsedConfig: &config.DevContainerConfig{},
	}, helper)
}

func TestWSLCRunArgsLeaveOutUnsupportedOptions(t *testing.T) {
	enabled := true
	args, err := wslcRunArgs(t, &driver.RunOptions{
		Image:       testImage,
		Init:        &enabled,
		CapAdd:      []string{testCapability},
		SecurityOpt: []string{"seccomp=unconfined"},
		Mounts: []*config.Mount{
			{Type: "bind", Source: "/a", Target: "/b", Other: []string{"consistency=cached"}},
		},
	})
	require.NoError(t, err)
	assert.Contains(t, args, testCapability)
	assert.Contains(t, args, "type=bind,src=/a,dst=/b")
	assert.NotContains(t, args, "--init")
	assert.NotContains(t, args, "--security-opt")
	assert.NotContains(t, args, "--sig-proxy=false")
}

func TestWSLCRunArgsRejectPrivileged(t *testing.T) {
	enabled := true
	_, err := wslcRunArgs(t, &driver.RunOptions{Image: testImage, Privileged: &enabled})
	require.ErrorIs(t, err, errWSLCPrivileged)
}

func TestWSLCRunArgsRejectForeignPlatform(t *testing.T) {
	_, err := wslcRunArgs(t, &driver.RunOptions{Image: testImage, Platform: "linux/s390x"})
	require.ErrorContains(t, err, "linux/s390x")
}

func TestBuildWSLCArgs(t *testing.T) {
	runtime, err := docker.RuntimeFromName("wslc")
	require.NoError(t, err)

	args, err := buildWSLCArgs(&build.BuildOptions{
		Dockerfile: testDockerfile,
		Images:     []string{"app:latest"},
		CacheFrom:  []string{"registry.example/cache"},
		Target:     testTarget,
		Load:       true,
	}, "", runtime)
	require.NoError(t, err)
	assert.Equal(t,
		[]string{"build", "-f", testDockerfile, "-t", "app:latest", "--target", testTarget}, args)

	_, err = buildWSLCArgs(&build.BuildOptions{CacheTo: []string{"type=inline"}}, "", runtime)
	require.Error(t, err)
}
