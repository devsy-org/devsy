package workspace

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/provider"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	pkgprovider "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type TroubleshootCmd struct {
	*flags.GlobalFlags
}

func NewTroubleshootCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &TroubleshootCmd{
		GlobalFlags: flags,
	}
	troubleshootCmd := &cobra.Command{
		Use:   "troubleshoot [workspace-path|workspace-name]",
		Short: "Print workspace troubleshooting information",
		Run: func(cobraCmd *cobra.Command, args []string) {
			cmd.Run(cobraCmd.Context(), args)
		},
		ValidArgsFunction: func(
			rootCmd *cobra.Command,
			args []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return completion.GetWorkspaceSuggestions(
				rootCmd,
				completion.SuggestionRequest{
					Context:    cmd.Context,
					Provider:   cmd.Provider,
					Args:       args,
					ToComplete: toComplete,
					Owner:      cmd.Owner,
				},
			)
		},
		Hidden: true,
	}

	return troubleshootCmd
}

type troubleshootInfo struct {
	CLIVersion      string
	Config          *config.Config
	Providers       map[string]provider.ProviderWithDefault
	Workspace       *pkgprovider.Workspace
	WorkspaceStatus client.Status

	Errors []PrintableError `json:",omitempty"`
}

func (info *troubleshootInfo) addErr(context string, err error) {
	info.Errors = append(info.Errors, PrintableError{fmt.Errorf("%s: %w", context, err)})
}

func printTroubleshootInfo(info *troubleshootInfo) {
	out, err := json.MarshalIndent(info, "", "  ")
	if err == nil {
		fmt.Print(string(out)) //nolint:forbidigo // CLI stdout output
	} else {
		fmt.Print(err)   //nolint:forbidigo // CLI stdout output
		fmt.Print(*info) //nolint:forbidigo // CLI stdout output
	}
}

func (cmd *TroubleshootCmd) Run(ctx context.Context, args []string) {
	info := &troubleshootInfo{CLIVersion: version.GetVersion()}

	// Print on every exit path, including panics.
	defer printTroubleshootInfo(info)

	// Collect as much as possible - partial info beats no info, so do not
	// return early on errors except where downstream steps require the result.
	var err error
	info.Config, err = config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		info.addErr("load config", err)
		// Without the devsy config no further troubleshooting is possible.
		return
	}

	info.Providers, err = collectProviders(info.Config)
	if err != nil {
		info.addErr("collect providers", err)
	}

	cmd.collectWorkspaceInfo(ctx, info, args)
}

func (cmd *TroubleshootCmd) collectWorkspaceInfo(
	ctx context.Context,
	info *troubleshootInfo,
	args []string,
) {
	workspaceClient, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: info.Config,
		Args:        args,
		Owner:       cmd.Owner,
	})
	if err != nil {
		info.addErr("get workspace", err)
		return
	}

	info.Workspace = workspaceClient.WorkspaceConfig()
	info.WorkspaceStatus, err = workspaceClient.Status(ctx, client.StatusOptions{})
	if err != nil {
		info.addErr("workspace status", err)
	}
}

// collectProviders collects and configures providers based on the given devsyConfig.
// It returns a map of providers with their default settings and an error if any occurs.
func collectProviders(
	devsyConfig *config.Config,
) (map[string]provider.ProviderWithDefault, error) {
	providers, err := workspace.LoadAllProviders(devsyConfig)
	if err != nil {
		return nil, err
	}

	configuredProviders := devsyConfig.Current().Providers
	if configuredProviders == nil {
		configuredProviders = map[string]*config.ProviderConfig{}
	}

	retMap := map[string]provider.ProviderWithDefault{}
	for k, entry := range providers {
		if configuredProviders[entry.Config.Name] == nil {
			continue
		}

		srcOptions := provider.MergeDynamicOptions(
			entry.Config.Options,
			configuredProviders[entry.Config.Name].DynamicOptions,
		)
		entry.Config.Options = srcOptions
		retMap[k] = provider.ProviderWithDefault{
			ProviderWithOptions: *entry,
			Default:             devsyConfig.Current().DefaultProvider == entry.Config.Name,
		}
	}

	return retMap, nil
}

// PrintableError serialises a wrapped error's message via json.Marshal.
type PrintableError struct{ error }

func (p PrintableError) MarshalJSON() ([]byte, error) { return json.Marshal(p.Error()) }
