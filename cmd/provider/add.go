package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const currentMicrosandboxSource = "github.com/devsy-org/devsy-provider-microsandbox"

// AddCmd holds the cmd flags.
type AddCmd struct {
	*flags.GlobalFlags

	Use           bool
	SingleMachine bool
	Options       []string

	Name         string
	FromExisting string
}

// NewAddCmd creates a new command.
func NewAddCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &AddCmd{
		GlobalFlags: f,
	}
	addCmd := &cobra.Command{
		Use:   "add [name, GitHub link, URL or path]",
		Short: "Add a provider",
		Args:  cobra.MaximumNArgs(1),
		PreRunE: func(cobraCommand *cobra.Command, args []string) error {
			if cmd.FromExisting != "" {
				return cobraCommand.MarkFlagRequired(names.Name)
			}

			return nil
		},
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			ctx := cobraCmd.Context()

			devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
			if err != nil {
				return err
			}
			return cmd.Run(ctx, devsyConfig, args)
		},
	}

	cliflags.Add(addCmd,
		cliflags.Bool(&cmd.SingleMachine, names.SingleMachine, false,
			"If enabled will use a single machine for all workspaces"),
		cliflags.String(
			&cmd.Name,
			names.Name,
			"",
			"The name for the new provider. If not specified, the name from the provider's configuration file will be used",
		),
		cliflags.String(
			&cmd.FromExisting,
			names.FromExisting,
			"",
			"The name of an existing provider to use as a template. Needs to be used in conjunction with the --name flag",
		),
		cliflags.Bool(&cmd.Use, names.Use, true,
			"If enabled will automatically activate the provider"),
		cliflags.StringArray(&cmd.Options, names.Option, nil,
			"Provider option in the form KEY=VALUE").Shorthand("o"),
	)

	return addCmd
}

func (cmd *AddCmd) Run(ctx context.Context, devsyConfig *config.Config, args []string) error {
	providerName := cmd.Name

	if err := validateOptionalProviderName(providerName); err != nil {
		return err
	}

	reporter, err := newStatusReporter(
		cmd.ResultFormat,
		os.Stdout,
		cmd.verbose(),
		cmd.NoStatus,
	)
	if err != nil {
		return err
	}
	resolved, err := cmd.resolveAddSource(ctx, args, providerName)
	if err != nil {
		return err
	}
	providerName = resolved.name

	unlockProviders, err := cmd.lockProviders(devsyConfig, providerName)
	if err != nil {
		return err
	}
	defer unlockProviders()
	devsyConfig, err = config.LoadConfig(devsyConfig.DefaultContext, cmd.Provider)
	if err != nil {
		return err
	}

	providerConfig, options, err := cmd.install(ctx, reporter, devsyConfig, resolved)
	if err != nil {
		return err
	}

	log.Infof("installed provider: providerName=%s", providerConfig.Name)
	installed := installedProvider{config: providerConfig, options: options}
	if !cmd.Use {
		return cmd.finishInactiveInstall(devsyConfig, installed)
	}

	return status.Run(
		ctx,
		reporter,
		status.Operation{Phase: status.PhaseReady, Step: providerConfig.Name},
		func(ctx context.Context) error {
			return cmd.useProvider(ctx, devsyConfig, installed, reporter)
		},
	)
}

func (cmd *AddCmd) install(
	ctx context.Context,
	reporter status.Reporter,
	devsyConfig *config.Config,
	resolved resolvedAddSource,
) (*provider.ProviderConfig, []string, error) {
	var providerConfig *provider.ProviderConfig
	var options []string
	err := status.Run(
		ctx,
		reporter,
		status.Operation{Phase: status.PhaseInstallingProvider, Step: resolved.name},
		func(ctx context.Context) error {
			var resolveErr error
			providerConfig, options, resolveErr = cmd.resolveProviderConfig(
				ctx,
				devsyConfig,
				resolved,
			)
			return resolveErr
		},
	)

	return providerConfig, options, err
}

func (cmd *AddCmd) verbose() bool {
	return log.InfoEnabled()
}

type resolvedAddSource struct {
	raw    []byte
	source *provider.ProviderSource
	name   string
}

func (cmd *AddCmd) resolveAddSource(
	ctx context.Context,
	args []string,
	providerName string,
) (resolvedAddSource, error) {
	if cmd.FromExisting != "" {
		return resolvedAddSource{name: providerName}, nil
	}
	if len(args) != 1 {
		return resolvedAddSource{}, fmt.Errorf("specify either a URL or path, " +
			"e.g. devsy provider add https://path/to/my/provider.yaml")
	}
	sourceInput := args[0]
	if sourceInput == provider.MicrosandboxDriver {
		sourceInput = currentMicrosandboxSource
	}
	raw, source, err := workspace.ResolveInstallableProvider(ctx, sourceInput)
	if err != nil {
		return resolvedAddSource{}, err
	}
	if providerName != "" {
		return resolvedAddSource{raw: raw, source: source, name: providerName}, nil
	}
	parsed, err := provider.ParseAuthorProvider(bytes.NewReader(raw))
	if err != nil {
		return resolvedAddSource{}, err
	}
	return resolvedAddSource{raw: raw, source: source, name: parsed.Name}, nil
}

func validateOptionalProviderName(providerName string) error {
	if providerName == "" {
		return nil
	}
	if provider.ProviderNameRegEx.MatchString(providerName) {
		return fmt.Errorf(
			"provider name can only include lowercase letters, numbers or dashes",
		)
	}
	if len(providerName) > 32 {
		return fmt.Errorf("provider name cannot be longer than 32 characters")
	}
	return nil
}

func (cmd *AddCmd) resolveProviderConfig(
	ctx context.Context,
	devsyConfig *config.Config,
	resolved resolvedAddSource,
) (*provider.ProviderConfig, []string, error) {
	providerName, raw, source := resolved.name, resolved.raw, resolved.source
	if cmd.FromExisting != "" {
		if devsyConfig.Current() == nil ||
			devsyConfig.Current().Providers[cmd.FromExisting] == nil {
			return nil, nil, fmt.Errorf("provider %s does not exist", cmd.FromExisting)
		}
		providerWithOptions, err := workspace.CloneProvider(
			ctx,
			devsyConfig,
			providerName,
			cmd.FromExisting,
		)
		if err != nil {
			return nil, nil, err
		}

		return providerWithOptions.Config, mergeOptions(
			providerWithOptions.Config.Options,
			providerWithOptions.State.Options,
			cmd.Options,
		), nil
	}

	c, err := workspace.AddProviderRaw(ctx, workspace.ProviderParams{
		DevsyConfig:  devsyConfig,
		ProviderName: providerName,
		Raw:          raw,
		Source:       source,
	})
	if err != nil {
		return nil, nil, err
	}
	return c, cmd.Options, nil
}

// installedProvider is a provider that was installed, with the options it used.
type installedProvider struct {
	config  *provider.ProviderConfig
	options []string
}

func (cmd *AddCmd) finishInactiveInstall(
	devsyConfig *config.Config,
	installed installedProvider,
) error {
	name := installed.config.Name
	if err := cmd.saveInactiveOptions(devsyConfig.DefaultContext, installed); err != nil {
		return errors.Join(err, DeleteProviderConfig(devsyConfig, name, true))
	}
	log.Infof("to initialize the provider, run: devsy provider init %s", name)
	return nil
}

func (cmd *AddCmd) saveInactiveOptions(contextName string, installed installedProvider) error {
	if len(installed.options) == 0 && !cmd.SingleMachine {
		return nil
	}
	options, err := provider.ParseOptions(installed.options)
	if err != nil {
		return fmt.Errorf("parse options: %w", err)
	}
	options, err = provider.ResolveOptionNames(installed.config, options)
	if err != nil {
		return err
	}

	return config.UpdateConfig(contextName, "", func(c *config.Config) error {
		state := c.Current().Providers[installed.config.Name]
		state.SingleMachine = cmd.SingleMachine
		if len(options) > 0 {
			state.Options = make(map[string]config.OptionValue, len(options))
			for name, value := range options {
				state.Options[name] = config.OptionValue{Value: value, UserProvided: true}
			}
		}
		return nil
	})
}

func (cmd *AddCmd) useProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	installed installedProvider,
	reporter status.Reporter,
) error {
	providerConfig, options := installed.config, installed.options
	configureErr := ConfigureProvider(ctx, ProviderOptionsConfig{
		Provider:           providerConfig,
		ContextName:        devsyConfig.DefaultContext,
		UserOptions:        options,
		DiscardPriorValues: true,
		SingleMachine:      &cmd.SingleMachine,
		Reporter:           reporter,
	})
	if configureErr != nil {
		devsyConfig, err := config.LoadConfig(devsyConfig.DefaultContext, "")
		if err != nil {
			return err
		}

		err = DeleteProvider(
			ctx,
			devsyConfig,
			providerConfig.Name,
			DeleteOptions{IgnoreNotFound: true, Force: true},
		)
		if err != nil {
			return fmt.Errorf("delete provider: %w", err)
		}

		return fmt.Errorf("configure provider: %w", configureErr)
	}

	return writeDefaultProvider(devsyConfig.DefaultContext, providerConfig.Name)
}

// mergeOptions combines user options with existing options, user provided options take precedence.
func mergeOptions(
	desiredOptions map[string]*types.Option,
	stateOptions map[string]config.OptionValue,
	userOptions []string,
) []string {
	retOptions := []string{}
	for key := range desiredOptions {
		userOption, ok := getUserOption(userOptions, key)
		if ok {
			retOptions = append(retOptions, userOption)
			continue
		}
		stateOption, ok := stateOptions[key]
		if !ok {
			continue
		}
		retOptions = append(retOptions, fmt.Sprintf("%s=%s", key, stateOption.Value))
	}

	return retOptions
}

func getUserOption(allOptions []string, optionKey string) (string, bool) {
	if len(allOptions) == 0 {
		return "", false
	}

	for _, option := range allOptions {
		splitted := strings.Split(option, "=")
		if len(splitted) == 1 {
			// ignore
			continue
		}
		if splitted[0] == optionKey {
			return option, true
		}
	}

	return "", false
}

// lockProviders locks the new provider and the one it copies from, in name
// order. The returned function releases every lock acquired so far.
func (cmd *AddCmd) lockProviders(devsyConfig *config.Config, providerName string) (func(), error) {
	names := []string{providerName}
	if cmd.FromExisting != "" && cmd.FromExisting != providerName {
		names = append(names, cmd.FromExisting)
		sort.Strings(names)
	}
	var unlocks []func()
	release := func() {
		for _, unlock := range unlocks {
			unlock()
		}
	}
	for _, name := range names {
		unlock, err := provider.LockProviderNamed(devsyConfig.DefaultContext, name)
		if err != nil {
			release()
			return nil, err
		}
		unlocks = append(unlocks, unlock)
	}
	return release, nil
}
