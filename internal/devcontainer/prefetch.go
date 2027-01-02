package devcontainer

import (
	"context"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

func (r *runner) prefetchImage(
	ctx context.Context,
	params *resolveParams,
	existing *config.ContainerDetails,
) func() {
	if existing != nil && !params.options.Recreate {
		return func() {}
	}
	conf := params.parsedConfig.Config
	prefetcher, ok := r.driver.(driver.ImagePrefetcher)
	if !ok || conf.Image == "" || isDockerFileConfig(conf) || isDockerComposeConfig(conf) {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	platform := r.workspaceConfig.CLIOptions.RunPlatform
	go func() {
		defer close(done)
		if err := prefetcher.PrefetchImage(ctx, conf.Image, platform); err != nil {
			log.Debugf("prefetch image %s: %v", conf.Image, err)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
