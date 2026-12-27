package devcontainer

import (
	"context"
	"slices"

	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func rejectHostSettings(settings []string) error {
	if len(settings) != 0 {
		return &trust.UntrustedError{Settings: settings}
	}
	return nil
}

func checkBuildTrust(ctx context.Context, params *buildImageParams) error {
	if params.options.HostTrust != trust.Ask {
		return nil
	}
	entries := params.extendedBuildInfo.MetadataConfig.Config
	overlay, err := overlayForParsedConfig(
		ctx,
		params.parsedConfig,
		params.options.ExtraDevContainerPath,
	)
	if err != nil {
		return err
	}
	if overlay != nil {
		entries = slices.Insert(
			slices.Clip(entries),
			0,
			metadata.DevContainerConfigToImageMetadata(overlay),
		)
	}
	merged, err := config.MergeConfiguration(params.parsedConfig.Config, entries)
	if err != nil {
		return err
	}
	return rejectHostSettings(
		restricted.MergedHostSettings(merged, params.substitutionContext.DevContainerID),
	)
}

func (r *runner) checkMergedTrust(
	p *resolveParams,
	merged *config.MergedDevContainerConfig,
) error {
	if p.options.HostTrust != trust.Ask ||
		r.workspaceConfig.Agent.Driver == provider.KubernetesDriver {
		return nil
	}
	return rejectHostSettings(
		restricted.MergedHostSettings(merged, p.substitutionContext.DevContainerID),
	)
}

func (r *runner) checkConfigTrust(
	mode string,
	substituted *config.SubstitutedConfig,
	devContainerID string,
) error {
	if mode != trust.Ask {
		return nil
	}
	return rejectHostSettings(r.hostSettings(substituted, devContainerID))
}

func (r *runner) hostSettings(
	substituted *config.SubstitutedConfig,
	devContainerID string,
) []string {
	conf := asWritten(substituted)
	if r.workspaceConfig.Agent.Driver == provider.KubernetesDriver {
		conf = &config.DevContainerConfig{
			InitializeCommand: conf.InitializeCommand,
		}
	}
	return restricted.HostSettings(conf, restricted.Scope{
		WorkspaceFolder: r.localWorkspaceFolder,
		DevContainerID:  devContainerID,
	})
}

func asWritten(substituted *config.SubstitutedConfig) *config.DevContainerConfig {
	shown := *substituted.Config
	if raw := substituted.Raw; raw != nil {
		if len(raw.InitializeCommand) > 0 {
			shown.InitializeCommand = raw.InitializeCommand
		}
		if len(raw.RunArgs) > 0 {
			shown.RunArgs = raw.RunArgs
		}
	}
	return &shown
}
