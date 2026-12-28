package devcontainer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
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
	return rejectHostSettings(append(
		restricted.MergedHostSettings(merged, params.substitutionContext.DevContainerID),
		restricted.HostVariableSettings(params.extendedBuildInfo.MetadataConfig.Raw)...,
	))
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

func scopedExtends(options UpOptions) bool {
	return options.RestrictHostAccess ||
		options.HostTrust == trust.Ask
}

func ignoresProjectConfig(source string) bool {
	spec, err := ParseSourceSpec(source)
	return err == nil && spec != nil && (spec.Kind == SourceImage || spec.Kind == SourceNone)
}

func (r *runner) checkExtendsScope(options UpOptions) error {
	if !scopedExtends(options) {
		return nil
	}
	selection := r.effectiveDevContainerSelection(options.CLIOptions)
	if ignoresProjectConfig(selection.source) {
		return nil
	}
	err := r.checkSelectedExtends(selection)
	switch {
	case err == nil || errors.Is(err, fs.ErrNotExist):
		return nil
	case !errors.Is(err, config.ErrExtendsOutside):
		return err
	case options.RestrictHostAccess:
		return fmt.Errorf("%w: %w", restricted.ErrHostAccess, err)
	default:
		return &trust.UntrustedError{
			Settings: []string{"read a file or image outside the repository through extends"},
		}
	}
}

func (r *runner) checkSelectedExtends(selection devContainerSelection) error {
	if selection.source != "" {
		return restricted.CheckExtends(r.localWorkspaceFolder, selection.path)
	}
	path := r.selectedConfigPath(selection)
	if path == "" {
		return nil
	}
	relative, err := filepath.Rel(r.localWorkspaceFolder, path)
	if err != nil {
		return err
	}
	return config.CheckExtendsContained(r.localWorkspaceFolder, relative)
}

func (r *runner) selectedConfigPath(selection devContainerSelection) string {
	folder := r.workspaceFolder()
	path, err := config.ResolveDevContainerPath(
		folder, selection.path, selectionParseOptions(folder, selection),
	)
	if err != nil {
		log.Debugf("no devcontainer.json to check: %v", err)
		return ""
	}
	return path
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
	settings := restricted.HostSettings(conf, restricted.Scope{
		WorkspaceFolder: r.localWorkspaceFolder,
		DevContainerID:  devContainerID,
	})
	if substituted.Raw == nil {
		return settings
	}
	return append(settings, restricted.HostVariableSettings(substituted.Raw)...)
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
