package devcontainer

import (
	"context"
	"fmt"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

// buildRecoveryContainerConfig rebuilds from a stripped-down config after a
// failed build, returning the recovery build info and the config that produced it.
func (r *runner) buildRecoveryContainerConfig(
	ctx context.Context,
	p *resolveParams,
	buildErr error,
) (*config.BuildInfo, *config.SubstitutedConfig, error) {
	log.Warnf("dev container build failed: %v", buildErr)
	log.Warn("recovery mode enabled: retrying with features and lifecycle commands " +
		"disabled so the workspace can start; fix devcontainer.json and rebuild to " +
		"restore the full container")

	recoveryConfig := recoveryDevContainerConfig(p.parsedConfig)

	buildInfo, err := r.build(
		ctx,
		recoveryConfig,
		p.substitutionContext,
		p.options.toBuildOptions(),
	)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"build recovery image: %w (original build error: %v)", err, buildErr,
		)
	}

	return buildInfo, recoveryConfig, nil
}

// recoveryDevContainerConfig strips features and lifecycle hooks, keeping a
// plain image but swapping a (possibly broken) Dockerfile for a known-good image.
// isRecoveryContainer reports whether an existing container was built in
// recovery mode, read from the label stamped at run time.
func isRecoveryContainer(details *config.ContainerDetails) bool {
	return details != nil &&
		details.Config.Labels[pkgconfig.DockerRecoveryLabel] == pkgconfig.LabelValueTrue
}

func (r *runner) noteRecoveryContainer(details *config.ContainerDetails) {
	if !isRecoveryContainer(details) {
		return
	}
	r.recovering = true
	log.Warn("this workspace is still running the recovery container; " +
		"after fixing devcontainer.json, run up with --recreate to rebuild it")
}

func recoveryDevContainerConfig(parsed *config.SubstitutedConfig) *config.SubstitutedConfig {
	cloned := config.CloneDevContainerConfig(parsed.Config)
	cloned.Features = nil
	cloned.OverrideFeatureInstallOrder = nil
	cloned.DevContainerActions = config.DevContainerActions{}

	if cloned.Image == "" {
		cloned.DockerfileContainer = config.DockerfileContainer{}
		cloned.Image = defaultRecoveryImage
	}

	return &config.SubstitutedConfig{
		Config:  cloned,
		Raw:     parsed.Raw,
		Overlay: parsed.Overlay,
	}
}
