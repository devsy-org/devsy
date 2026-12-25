package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/providercatalog"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// ListCmd holds the list cmd flags.
type ListCmd struct {
	*flags.GlobalFlags
	Available bool
}

// NewListCmd creates a new command.
func NewListCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &ListCmd{
		GlobalFlags: flags,
	}
	listCmd := &cobra.Command{
		Use:         "list",
		Aliases:     []string{"ls"},
		Short:       "List providers",
		Args:        cobra.NoArgs,
		Annotations: telemetry.SkipInUIAnnotation(),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cliflags.Add(
		listCmd,
		cliflags.Bool(
			&cmd.Available,
			names.Available,
			false,
			"List providers available for installation rather than installed ones",
		),
	)

	return listCmd
}

type ProviderWithDefault struct {
	workspace.ProviderWithOptions `json:",inline"`

	Default bool `json:"default,omitempty"`
}

// Run runs the command logic.
func (cmd *ListCmd) Run(ctx context.Context) error {
	if cmd.Available {
		return cmd.runAvailable(ctx)
	}
	return cmd.runInstalled(ctx)
}

// runInstalled lists installed providers.
func (cmd *ListCmd) runInstalled(_ context.Context) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	providers, err := workspace.LoadAllProviders(devsyConfig)
	if err != nil {
		return err
	}

	configuredProviders := devsyConfig.Current().Providers
	if configuredProviders == nil {
		configuredProviders = map[string]*config.ProviderConfig{}
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	switch mode {
	case output.ModePlain:
		return cmd.renderInstalledPlain(devsyConfig, providers)
	case output.ModeJSON:
		return cmd.renderInstalledJSON(devsyConfig, configuredProviders, providers)
	}

	return nil
}

// renderInstalledPlain renders installed providers in plain text format.
func (cmd *ListCmd) renderInstalledPlain(
	devsyConfig *config.Config,
	providers map[string]*workspace.ProviderWithOptions,
) error {
	tableEntries := [][]string{}
	for _, entry := range providers {
		lifecycle := ""
		if entry.Deprecated {
			lifecycle = "deprecated"
		}
		tableEntries = append(tableEntries, []string{
			entry.Config.Name,
			entry.Config.Version,
			strconv.FormatBool(devsyConfig.Current().DefaultProvider == entry.Config.Name),
			string(entry.Status),
			lifecycle,
			entry.Config.Description,
		})
	}
	sort.SliceStable(tableEntries, func(i, j int) bool {
		return tableEntries[i][0] < tableEntries[j][0]
	})

	table.Print([]string{
		"Name",
		"Version",
		"Default",
		"Status",
		"Lifecycle",
		"Description",
	}, tableEntries)

	return nil
}

// renderInstalledJSON renders installed providers in JSON format.
func (cmd *ListCmd) renderInstalledJSON(
	devsyConfig *config.Config,
	configuredProviders map[string]*config.ProviderConfig,
	providers map[string]*workspace.ProviderWithOptions,
) error {
	retMap := map[string]ProviderWithDefault{}
	for k, entry := range providers {
		var dynamicOptions map[string]*types.Option
		if configuredProviders[entry.Config.Name] != nil {
			dynamicOptions = configuredProviders[entry.Config.Name].DynamicOptions
		}

		srcOptions := MergeDynamicOptions(entry.Config.Options, dynamicOptions)
		retMap[k] = ProviderWithDefault{
			ProviderWithOptions: withoutPasswords(*entry, srcOptions),
			Default:             devsyConfig.Current().DefaultProvider == entry.Config.Name,
		}
	}

	out, err := json.MarshalIndent(retMap, "", "  ")
	if err != nil {
		return err
	}
	//nolint:forbidigo
	fmt.Println(string(out))

	return nil
}

// runAvailable lists providers available for installation.
func (cmd *ListCmd) runAvailable(ctx context.Context) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}

	catalog, err := providercatalog.Load(ctx)
	if err != nil {
		return err
	}
	providers := catalog.Names()

	switch mode {
	case output.ModePlain:
		return cmd.renderAvailablePlain(providers)
	case output.ModeJSON:
		return cmd.renderAvailableJSON(providers)
	}

	return nil
}

// renderAvailablePlain renders available providers in plain text format.
func (cmd *ListCmd) renderAvailablePlain(providers []string) error {
	_, _ = fmt.Fprintln(os.Stdout, "List of available providers from "+config.RepoOwner+":")
	rows := make([][]string, 0, len(providers))
	for _, name := range providers {
		rows = append(rows, []string{name})
	}
	table.Print([]string{"Provider"}, rows)

	return nil
}

// renderAvailableJSON renders available providers in JSON format.
func (cmd *ListCmd) renderAvailableJSON(providers []string) error {
	if providers == nil {
		providers = []string{}
	}
	out, err := json.MarshalIndent(providers, "", "  ")
	if err != nil {
		return err
	}
	//nolint:forbidigo
	fmt.Println(string(out))

	return nil
}

func withoutPasswords(
	entry workspace.ProviderWithOptions,
	definitions map[string]*types.Option,
) workspace.ProviderWithOptions {
	providerConfig := *entry.Config
	providerConfig.Options = provider2.MaskPasswordDefaults(definitions)
	entry.Config = &providerConfig
	if entry.State != nil {
		state := *entry.State
		state.Options = provider2.MaskPasswordValues(state.Options, definitions)
		state.DynamicOptions = provider2.MaskPasswordDefaults(state.DynamicOptions)
		state.RetainedOptions = nil
		state.RetainedSource = ""
		entry.State = &state
	}
	return entry
}
