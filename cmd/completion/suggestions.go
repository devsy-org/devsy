package completion

import (
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

func RegisterFlagCompletionFuns(rootCmd *cobra.Command, globalFlags *flags.GlobalFlags) error {
	if err := rootCmd.RegisterFlagCompletionFunc(
		names.Provider,
		ProviderCompleter(globalFlags),
	); err != nil {
		return err
	}

	return rootCmd.RegisterFlagCompletionFunc(
		names.Context,
		ContextCompleter(globalFlags),
	)
}

// ProviderCompleter returns a Cobra ValidArgsFunction/flag completion function
// backed by GetProviderSuggestions.
func ProviderCompleter(
	globalFlags *flags.GlobalFlags,
) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return makeCompleter(globalFlags, GetProviderSuggestions)
}

// WorkspaceCompleter returns a Cobra ValidArgsFunction backed by
// GetWorkspaceSuggestions.
func WorkspaceCompleter(
	globalFlags *flags.GlobalFlags,
) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return makeCompleter(globalFlags, GetWorkspaceSuggestions)
}

// ContextCompleter returns a Cobra completion function backed by
// GetContextSuggestions.
func ContextCompleter(
	globalFlags *flags.GlobalFlags,
) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return makeCompleter(globalFlags, GetContextSuggestions)
}

func makeCompleter(
	globalFlags *flags.GlobalFlags,
	fn func(*cobra.Command, SuggestionRequest) ([]string, cobra.ShellCompDirective),
) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		return fn(cmd.Root(), SuggestionRequest{
			Context:    globalFlags.Context,
			Provider:   globalFlags.Provider,
			Args:       args,
			ToComplete: toComplete,
			Owner:      globalFlags.Owner,
		})
	}
}

// SuggestionRequest carries the inputs of the completion helpers.
type SuggestionRequest struct {
	Context    string
	Provider   string
	Args       []string
	ToComplete string
	Owner      platform.OwnerFilter
}

func GetWorkspaceSuggestions(
	rootCmd *cobra.Command,
	req SuggestionRequest,
) ([]string, cobra.ShellCompDirective) {
	context, provider, toComplete, owner := req.Context, req.Provider, req.ToComplete, req.Owner
	devsyConfig, err := config.LoadConfig(context, provider)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	workspaces, err := workspace.List(rootCmd.Context(), devsyConfig, false, owner)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	var suggestions []string
	for _, ws := range workspaces {
		if strings.HasPrefix(ws.ID, toComplete) {
			suggestions = append(suggestions, ws.ID)
		}
	}
	return suggestions, cobra.ShellCompDirectiveNoFileComp
}

func GetProviderSuggestions(
	rootCmd *cobra.Command,
	req SuggestionRequest,
) ([]string, cobra.ShellCompDirective) {
	context, provider, toComplete := req.Context, req.Provider, req.ToComplete
	devsyConfig, err := config.LoadConfig(context, provider)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	providers, err := workspace.LoadAllProviders(devsyConfig)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	var suggestions []string
	for _, provider := range providers {
		if strings.HasPrefix(provider.Config.Name, toComplete) {
			suggestions = append(suggestions, provider.Config.Name)
		}
	}
	return suggestions, cobra.ShellCompDirectiveNoFileComp
}

func GetContextSuggestions(
	rootCmd *cobra.Command,
	req SuggestionRequest,
) ([]string, cobra.ShellCompDirective) {
	context, provider, toComplete := req.Context, req.Provider, req.ToComplete
	devsyConfig, err := config.LoadConfig(context, provider)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	var suggestions []string
	for contextName := range devsyConfig.Contexts {
		if strings.HasPrefix(contextName, toComplete) {
			suggestions = append(suggestions, contextName)
		}
	}

	return suggestions, cobra.ShellCompDirectiveNoFileComp
}
