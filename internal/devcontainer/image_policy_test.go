package devcontainer

import (
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/imagepolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	acmeDockerfile = "FROM ghcr.io/acme/base"
	publicImage    = "ubuntu"
)

func acmeOnly(t *testing.T) imagepolicy.Policy {
	t.Helper()
	policy, err := imagepolicy.Parse([]string{"ghcr.io/acme/**"})
	require.NoError(t, err)
	return policy
}

func TestCheckContainerSettings(t *testing.T) {
	require.NoError(t, checkContainerSettings(&config.DevContainerConfig{
		RunArgs: []string{"--add-host=a:1.2.3.4", "--init"},
	}))
	for _, args := range [][]string{
		{publicImage},
		{"--name"},
		{"--name", "x"},
		{"-u", containerRootUser},
		{"--mount=type=image,source=ubuntu,target=/x"},
	} {
		conf := &config.DevContainerConfig{RunArgs: args}
		assert.ErrorIs(t, checkContainerSettings(conf), imagepolicy.ErrNotAllowed, args)
	}
}

func TestCheckCacheSources(t *testing.T) {
	policy := acmeOnly(t)
	conf := &config.DevContainerConfig{}
	require.NoError(t, checkCacheSources(policy, conf, provider.BuildOptions{}))
	options := provider.BuildOptions{CacheFrom: []string{publicImage}}
	require.Error(t, checkCacheSources(policy, conf, options))
}

func TestCheckComposeProject(t *testing.T) {
	policy := acmeOnly(t)
	allowed := composetypes.ServiceConfig{Image: "ghcr.io/acme/db"}
	built := composetypes.ServiceConfig{Build: &composetypes.BuildConfig{
		DockerfileInline: acmeDockerfile,
	}}
	require.NoError(t, checkComposeProject(policy, &composetypes.Project{
		Services: composetypes.Services{"db": allowed, "worker": built},
	}))

	require.Error(t, checkComposeProject(policy, &composetypes.Project{
		Services:         composetypes.Services{"db": allowed},
		DisabledServices: composetypes.Services{"profiled": {Image: publicImage}},
	}))

	refused := map[string]composetypes.ServiceConfig{
		"public image": {Image: "postgres"},
		"tag of a build": {
			Image: "web",
			Build: &composetypes.BuildConfig{DockerfileInline: acmeDockerfile},
		},
		"base": {Build: &composetypes.BuildConfig{DockerfileInline: "FROM ubuntu"}},
		"build argument": {Build: &composetypes.BuildConfig{
			DockerfileInline: "ARG B=ghcr.io/acme/base\nFROM $B",
			Args:             composetypes.NewMappingWithEquals([]string{"B=ubuntu"}),
		}},
		"docker image context": {Build: &composetypes.BuildConfig{
			DockerfileInline:   acmeDockerfile,
			AdditionalContexts: composetypes.Mapping{"x": "docker-image://ubuntu"},
		}},
		"remote context": {Build: &composetypes.BuildConfig{Context: "https://example.com/r.git"}},
		"image volume": {
			Image:   "ghcr.io/acme/db",
			Volumes: []composetypes.ServiceVolumeConfig{{Type: imageMount, Source: publicImage}},
		},
	}
	for name, service := range refused {
		err := checkComposeProject(policy, &composetypes.Project{
			Services: composetypes.Services{"web": service},
		})
		assert.ErrorIs(t, err, imagepolicy.ErrNotAllowed, name)
	}
}
