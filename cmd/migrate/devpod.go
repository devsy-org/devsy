package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/cmd/flags"
	providercmd "github.com/devsy-org/devsy/cmd/provider"
	"github.com/devsy-org/devsy/internal/devpodimport"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

type devPodCmd struct {
	*flags.GlobalFlags

	devPodHome string
	apply      bool
	resolve    devpodimport.ManifestResolver
	out        io.Writer
}

func newDevPodCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &devPodCmd{
		GlobalFlags: globalFlags,
		resolve:     devpodimport.ResolveManifest,
		out:         os.Stdout,
	}
	devPodCommand := &cobra.Command{
		Use:   "devpod",
		Short: "Copy contexts, settings and providers from DevPod",
		Long: "Show what can be brought over from DevPod, and do it with --apply.\n\n" +
			"DevPod's files are only read. Workspaces are not created: the plan prints\n" +
			"the command that recreates each one.",
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.run(cobraCmd.Context())
		},
	}
	cliflags.Add(
		devPodCommand,
		cliflags.Bool(
			&cmd.apply,
			names.Apply,
			false,
			"Make the changes instead of only showing them",
		),
		cliflags.String(
			&cmd.devPodHome,
			names.DevPodHome,
			"",
			"DevPod's home directory (default $DEVPOD_HOME or ~/.devpod)"),
	)
	return devPodCommand
}

func (cmd *devPodCmd) run(ctx context.Context) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	plan, err := cmd.plan(ctx)
	if err != nil {
		return err
	}
	var applyErr error
	if cmd.apply {
		applyErr = cmd.applyPlan(ctx, plan)
		plan.Applied = true
	}
	if err := writePlan(cmd.out, mode, plan); err != nil {
		return err
	}
	return applyErr
}

func (cmd *devPodCmd) plan(ctx context.Context) (*devpodimport.Plan, error) {
	home, err := devpodimport.Home(cmd.devPodHome)
	if err != nil {
		return nil, err
	}
	devsyHome, err := config.GetConfigDir()
	if err != nil {
		return nil, err
	}
	if filepath.Clean(devsyHome) == filepath.Clean(home) {
		return nil, fmt.Errorf("DevPod and Devsy share the directory %s", home)
	}
	devsyConfig, err := config.LoadConfig("", "")
	if err != nil {
		return nil, err
	}
	planner := &devpodimport.Planner{
		Devsy:    devsyConfig,
		Resolve:  cmd.resolve,
		Existing: provider.ProviderExists,
	}
	return planner.Plan(ctx, home)
}

func (cmd *devPodCmd) applyPlan(ctx context.Context, plan *devpodimport.Plan) error {
	var failures []error
	for _, planned := range plan.Contexts {
		if planned.Action == devpodimport.ActionSkip {
			continue
		}
		if err := applyContext(planned); err != nil {
			planned.Action, planned.Reason = devpodimport.ActionFailed, err.Error()
			failures = append(failures, fmt.Errorf("context %s: %w", planned.Name, err))
			continue
		}
		failures = append(failures, cmd.applyProviders(ctx, planned)...)
		if err := applyDefaultProvider(planned); err != nil {
			failures = append(failures, fmt.Errorf("context %s: %w", planned.Name, err))
		}
	}
	return errors.Join(failures...)
}

func applyContext(planned *devpodimport.Context) error {
	return config.UpdateConfig("", "", func(devsyConfig *config.Config) error {
		target := devsyConfig.Contexts[planned.Name]
		if target == nil {
			target = &config.ContextConfig{}
			devsyConfig.Contexts[planned.Name] = target
		}
		for _, option := range planned.Options {
			if target.Options == nil {
				target.Options = map[string]config.OptionValue{}
			}
			if target.Options[option.Name].Value == "" {
				target.Options[option.Name] = config.OptionValue{
					Value:        option.Raw(),
					UserProvided: true,
				}
			}
		}
		return nil
	})
}

func (cmd *devPodCmd) applyProviders(ctx context.Context, planned *devpodimport.Context) []error {
	var failures []error
	for _, wanted := range planned.Providers {
		if wanted.Action != devpodimport.ActionAdd {
			continue
		}
		if err := cmd.addProvider(ctx, planned.Name, wanted); err != nil {
			wanted.Action, wanted.Reason = devpodimport.ActionFailed, err.Error()
			failures = append(failures, fmt.Errorf("provider %s: %w", wanted.Name, err))
		}
	}
	return failures
}

func (cmd *devPodCmd) addProvider(
	ctx context.Context,
	contextName string,
	wanted *devpodimport.Provider,
) error {
	globalFlags := *cmd.GlobalFlags
	globalFlags.Context = contextName
	globalFlags.Provider = ""
	globalFlags.ResultFormat = output.ModePlain
	globalFlags.NoStatus = true

	devsyConfig, err := config.LoadConfig(contextName, "")
	if err != nil {
		return err
	}
	add := &providercmd.AddCmd{GlobalFlags: &globalFlags, Name: wanted.Name}
	if err := add.Run(ctx, devsyConfig, []string{wanted.From()}); err != nil {
		return err
	}
	return saveProviderOptions(contextName, wanted)
}

func saveProviderOptions(contextName string, wanted *devpodimport.Provider) error {
	if len(wanted.Options) == 0 {
		return nil
	}
	return config.UpdateConfig(contextName, "", func(devsyConfig *config.Config) error {
		current := devsyConfig.Current()
		if current.Providers == nil {
			current.Providers = map[string]*config.ProviderConfig{}
		}
		entry := current.Providers[wanted.Name]
		if entry == nil {
			entry = &config.ProviderConfig{}
			current.Providers[wanted.Name] = entry
		}
		if entry.Options == nil {
			entry.Options = map[string]config.OptionValue{}
		}
		for _, option := range wanted.Options {
			entry.Options[option.Name] = config.OptionValue{
				Value:        option.Raw(),
				UserProvided: true,
			}
		}
		return nil
	})
}

func applyDefaultProvider(planned *devpodimport.Context) error {
	name := planned.DefaultProvider
	if name == "" || !provider.ProviderExists(planned.Name, name) {
		return nil
	}
	return config.UpdateConfig("", "", func(devsyConfig *config.Config) error {
		target := devsyConfig.Contexts[planned.Name]
		if target != nil && target.DefaultProvider == "" {
			target.DefaultProvider = name
		}
		return nil
	})
}
