package devcontainer

import (
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func (r *runner) checkRestrictedConfig(
	substituted *config.SubstitutedConfig,
	options UpOptions,
	devContainerID string,
) error {
	if !options.RestrictHostAccess {
		return nil
	}
	return restricted.CheckConfig(substituted, restricted.Scope{
		WorkspaceFolder:       r.localWorkspaceFolder,
		DevContainerID:        devContainerID,
		LimitedComposeProject: options.LimitedComposeProject,
	})
}

func checkRestrictedMerged(
	options UpOptions,
	merged *config.MergedDevContainerConfig,
	metadata *config.ImageMetadataConfig,
	devContainerID string,
) error {
	if !options.RestrictHostAccess {
		return nil
	}
	return restricted.CheckMerged(merged, metadata, devContainerID)
}
