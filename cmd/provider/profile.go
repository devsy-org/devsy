package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/output"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/table"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	nameHeader        = "Name"
	descriptionHeader = "Description"
)

type ProfileCmd struct {
	*flags.GlobalFlags

	Options     []string
	Description string
}

func NewProfileCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	profileCmd := &cobra.Command{
		Use:   "profile",
		Short: "Manage machine profiles",
		Long: "A machine profile is a name for a set of provider options, " +
			"used with 'devsy workspace up --machine-profile'.",
	}
	profileCmd.AddCommand(newProfileListCmd(globalFlags))
	profileCmd.AddCommand(newProfileSetCmd(globalFlags))
	profileCmd.AddCommand(newProfileDeleteCmd(globalFlags))
	return profileCmd
}

func newProfileListCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ProfileCmd{GlobalFlags: globalFlags}
	return &cobra.Command{
		Use:     "list [provider]",
		Aliases: []string{"ls"},
		Short:   "List the machine profiles of a provider",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.list(args, os.Stdout)
		},
	}
}

func newProfileSetCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ProfileCmd{GlobalFlags: globalFlags}
	setCmd := &cobra.Command{
		Use:   "set <provider> <name> --provider-option KEY=VALUE",
		Short: "Create or replace your own machine profile",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.set(args[0], args[1])
		},
	}
	cliflags.Add(
		setCmd,
		cliflags.StringArray(&cmd.Options, names.ProviderOption, nil,
			"Provider option (KEY=VALUE, repeatable)"),
		cliflags.String(&cmd.Description, names.Description, "",
			"What the profile is for"),
	)
	return setCmd
}

func newProfileDeleteCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ProfileCmd{GlobalFlags: globalFlags}
	return &cobra.Command{
		Use:     "delete <provider> <name>",
		Aliases: []string{"rm"},
		Short:   "Delete your own machine profile",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.delete(args[0], args[1])
		},
	}
}

func (cmd *ProfileCmd) load(name string) (*config.Config, *provider2.ProviderConfig, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, nil, err
	}
	if name == "" {
		name = devsyConfig.Current().DefaultProvider
	}
	if name == "" {
		return nil, nil, errors.New("specify a provider")
	}
	found, err := workspace.FindProvider(devsyConfig, name)
	if err != nil {
		return nil, nil, err
	}
	return devsyConfig, found.Config, nil
}

func (cmd *ProfileCmd) list(args []string, out io.Writer) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	devsyConfig, providerConfig, err := cmd.load(name)
	if err != nil {
		return err
	}
	profiles, err := provider2.ListMachineProfiles(devsyConfig.DefaultContext, providerConfig)
	if err != nil {
		return err
	}
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(profiles)
	}
	rows := make([][]string, 0, len(profiles))
	for _, profile := range profiles {
		options := make([]string, 0, len(profile.Options))
		for _, key := range slices.Sorted(maps.Keys(profile.Options)) {
			options = append(options, key+"="+profile.Options[key])
		}
		rows = append(rows, []string{
			profile.Name, profile.Origin, profile.Description, strings.Join(options, " "),
		})
	}
	table.Print([]string{nameHeader, "Origin", descriptionHeader, "Options"}, rows)
	return nil
}

func (cmd *ProfileCmd) set(providerName, profileName string) error {
	devsyConfig, providerConfig, err := cmd.load(providerName)
	if err != nil {
		return err
	}
	options, err := provider2.ParseOptions(cmd.Options)
	if err != nil {
		return err
	}
	profile := &provider2.MachineProfile{Description: cmd.Description, Options: options}
	if err := provider2.ValidateMachineProfile(providerConfig, profileName, profile); err != nil {
		return err
	}
	for key := range options {
		if providerConfig.Options[key].Password {
			return fmt.Errorf("%s is a secret, so a machine profile cannot hold it", key)
		}
	}
	profiles, err := provider2.LoadUserMachineProfiles(
		devsyConfig.DefaultContext, providerConfig.Name,
	)
	if err != nil {
		return err
	}
	profiles[profileName] = profile
	if err := provider2.SaveUserMachineProfiles(
		devsyConfig.DefaultContext, providerConfig.Name, profiles,
	); err != nil {
		return err
	}
	log.Infof("saved machine profile %s for provider %s", profileName, providerConfig.Name)
	return nil
}

func (cmd *ProfileCmd) delete(providerName, profileName string) error {
	devsyConfig, providerConfig, err := cmd.load(providerName)
	if err != nil {
		return err
	}
	profiles, err := provider2.LoadUserMachineProfiles(
		devsyConfig.DefaultContext, providerConfig.Name,
	)
	if err != nil {
		return err
	}
	if _, ok := profiles[profileName]; !ok {
		return fmt.Errorf("you have no machine profile %q for provider %s",
			profileName, providerConfig.Name)
	}
	delete(profiles, profileName)
	return provider2.SaveUserMachineProfiles(
		devsyConfig.DefaultContext, providerConfig.Name, profiles,
	)
}
