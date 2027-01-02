package devcontainer

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

type prefetchDriver struct {
	driver.Driver
	pulled chan string
}

func (d prefetchDriver) PrefetchImage(_ context.Context, image, platform string) error {
	d.pulled <- image + " " + platform
	return nil
}

func TestPrefetchImagePullsOnlyPlainImageConfigs(t *testing.T) {
	pulled := make(chan string, 2)
	r := &runner{
		driver:          prefetchDriver{pulled: pulled},
		workspaceConfig: &provider2.AgentWorkspaceInfo{},
	}
	r.workspaceConfig.CLIOptions.RunPlatform = "linux/amd64"

	image := &config.DevContainerConfig{}
	image.Image = testImage
	stop := r.prefetchImage(t.Context(), prefetchParams(image, false), nil)
	assert.Equal(t, testImage+" linux/amd64", <-pulled)
	stop()

	existing := &config.ContainerDetails{}
	r.prefetchImage(t.Context(), prefetchParams(image, true), existing)()
	assert.Equal(t, testImage+" linux/amd64", <-pulled)

	built := &config.DevContainerConfig{}
	built.Image, built.Dockerfile = testImage, structuralDockerfile
	r.prefetchImage(t.Context(), prefetchParams(built, false), nil)()
	r.prefetchImage(t.Context(), prefetchParams(image, false), existing)()
	assert.Empty(t, pulled)
}

func prefetchParams(conf *config.DevContainerConfig, recreate bool) *resolveParams {
	return &resolveParams{
		parsedConfig: &config.SubstitutedConfig{Config: conf},
		options:      UpOptions{CLIOptions: provider2.CLIOptions{Recreate: recreate}},
	}
}
