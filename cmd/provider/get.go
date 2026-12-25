package provider

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"sort"
	"strconv"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// GetCmd holds the get cmd flags.
type GetCmd struct {
	*flags.GlobalFlags

	Hidden bool
}

// NewGetCmd creates a new command.
func NewGetCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &GetCmd{
		GlobalFlags: flags,
	}
	getCmd := &cobra.Command{
		Use:   "get [provider]",
		Short: "Show provider info and current options",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.ProviderCompleter(cmd.GlobalFlags),
	}

	cliflags.Add(
		getCmd,
		cliflags.Bool(&cmd.Hidden, names.Hidden, false, "If true, will also show hidden options."),
	)
	return getCmd
}

type optionWithValue struct {
	types.Option `json:",inline"`

	Children []string `json:"children,omitempty"`
	Value    string   `json:"value,omitempty"`
}

// Run runs the command logic.
func (cmd *GetCmd) Run(ctx context.Context, args []string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	providerName, err := resolveProviderName(args, devsyConfig.Current().DefaultProvider)
	if err != nil {
		return err
	}
	if err := assertProviderMatchesGlobal(providerName, cmd.Provider); err != nil {
		return err
	}

	providerWithOptions, err := workspace.FindProvider(
		devsyConfig,
		providerName,
	)
	if err != nil {
		return err
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	return printOptions(devsyConfig, providerWithOptions, mode, cmd.Hidden)
}

func printOptions(
	devsyConfig *config.Config,
	provider *workspace.ProviderWithOptions,
	format string,
	showHidden bool,
) error {
	entryOptions := devsyConfig.ProviderOptions(provider.Config.Name)
	dynamicOptions := devsyConfig.DynamicProviderOptionDefinitions(provider.Config.Name)
	srcOptions := MergeDynamicOptions(provider.Config.Options, dynamicOptions)
	switch format {
	case output.ModePlain:
		printOptionsPlain(srcOptions, entryOptions, showHidden)
	case output.ModeJSON:
		return printOptionsJSON(srcOptions, entryOptions, showHidden)
	}

	return nil
}

func printOptionsPlain(
	srcOptions map[string]*types.Option,
	entryOptions map[string]config.OptionValue,
	showHidden bool,
) {
	tableEntries := [][]string{}
	for optionName, entry := range srcOptions {
		if !showHidden && entry.Hidden {
			continue
		}

		value := entryOptions[optionName].Value
		defaultValue := entry.Default
		if entry.Password {
			value = maskSet(value)
			defaultValue = maskSet(defaultValue)
		}

		tableEntries = append(tableEntries, []string{
			optionName,
			strconv.FormatBool(entry.Required),
			entry.Description,
			defaultValue,
			value,
		})
	}
	sort.SliceStable(tableEntries, func(i, j int) bool {
		return tableEntries[i][0] < tableEntries[j][0]
	})

	table.Print([]string{
		"Name",
		"Required",
		"Description",
		"Default",
		"Value",
	}, tableEntries)
}

func printOptionsJSON(
	srcOptions map[string]*types.Option,
	entryOptions map[string]config.OptionValue,
	showHidden bool,
) error {
	options := map[string]optionWithValue{}
	for optionName, entry := range srcOptions {
		if !showHidden && entry.Hidden {
			continue
		}

		option := optionWithValue{
			Option:   *entry,
			Children: entryOptions[optionName].Children,
			Value:    entryOptions[optionName].Value,
		}
		if entry.Password {
			option.Default = maskSet(option.Default)
			option.Value = maskSet(option.Value)
		}
		options[optionName] = option
	}

	out, err := json.MarshalIndent(options, "", "  ")
	if err != nil {
		return err
	}
	_, _ = os.Stdout.Write(out)
	return nil
}

// MergeDynamicOptions merges the static provider options and dynamic options.
func MergeDynamicOptions(
	options map[string]*types.Option,
	dynamicOptions config.OptionDefinitions,
) map[string]*types.Option {
	retOptions := map[string]*types.Option{}
	maps.Copy(retOptions, options)
	maps.Copy(retOptions, dynamicOptions)

	return retOptions
}

func maskSet(value string) string {
	if value == "" {
		return ""
	}
	return provider2.MaskedOptionValue
}
