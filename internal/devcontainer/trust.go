package devcontainer

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func (r *runner) checkTrust(mode string, settings []string) error {
	settings = slices.DeleteFunc(settings, func(setting string) bool {
		return slices.Contains(r.warnedSettings, setting)
	})
	if len(settings) == 0 {
		return nil
	}
	switch mode {
	case trust.Ask:
		return &trust.UntrustedError{Settings: settings}
	case trust.Warn:
		r.warnedSettings = append(r.warnedSettings, settings...)
		log.Warnf(
			"This repository is not trusted, and it wants to %s. Devsy continued, "+
				"but a later release will stop here. Pass --trust if you trust it.",
			strings.Join(settings, "; "),
		)
	}
	return nil
}

func scopedExtends(options UpOptions) bool {
	return options.RestrictHostAccess ||
		slices.Contains([]string{trust.Ask, trust.Warn}, options.HostTrust)
}

func (r *runner) checkExtendsScope(options UpOptions) error {
	if !scopedExtends(options) {
		return nil
	}
	selection := r.effectiveDevContainerSelection(options.CLIOptions)
	err := restricted.CheckExtends(r.localWorkspaceFolder, selection.path)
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
