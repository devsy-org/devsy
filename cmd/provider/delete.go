package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// DeleteCmd holds the delete cmd flags.
type DeleteCmd struct {
	*flags.GlobalFlags

	IgnoreNotFound bool
	Force          bool
}

// NewDeleteCmd creates a new command.
func NewDeleteCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &DeleteCmd{
		GlobalFlags: flags,
	}
	deleteCmd := &cobra.Command{
		Use:     "delete [name]",
		Aliases: []string{"rm"},
		Short:   "Delete a provider",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
		ValidArgsFunction: func(
			rootCmd *cobra.Command,
			args []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return completion.GetProviderSuggestions(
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
	}

	cliflags.Add(deleteCmd,
		cliflags.Bool(&cmd.IgnoreNotFound, names.IgnoreNotFound, false,
			"Treat \"provider not found\" as a successful delete"),
		cliflags.Bool(&cmd.Force, names.Force, false,
			"Force delete the provider and ignore provider is already used"),
	)
	_ = deleteCmd.Flags().MarkHidden(names.Force)
	return deleteCmd
}

func (cmd *DeleteCmd) Run(ctx context.Context, args []string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	provider := devsyConfig.Current().DefaultProvider
	if len(args) > 0 {
		provider = args[0]
	} else if provider == "" {
		return fmt.Errorf("specify a provider to delete")
	}

	unlock, err := provider2.LockProvider(devsyConfig.DefaultContext, provider)
	if err != nil {
		return err
	}
	defer unlock()

	devsyConfig, err = config.LoadConfig(devsyConfig.DefaultContext, cmd.Provider)
	if err != nil {
		return err
	}

	// delete the provider
	err = DeleteProvider(
		ctx,
		devsyConfig,
		provider,
		DeleteOptions{IgnoreNotFound: cmd.IgnoreNotFound, Force: cmd.Force},
	)
	if err != nil {
		return err
	}

	log.Infof("deleted provider: provider=%s", provider)
	return nil
}

// DeleteOptions controls DeleteProvider.
type DeleteOptions struct {
	IgnoreNotFound bool
	Force          bool
}

func DeleteProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	provider string,
	opts DeleteOptions,
) error {
	if !opts.Force {
		if err := checkProviderUnused(ctx, devsyConfig, provider); err != nil {
			return err
		}
	}

	return DeleteProviderConfig(devsyConfig, provider, opts.IgnoreNotFound)
}

// checkProviderUnused fails while a platform instance or workspace still uses the provider.
func checkProviderUnused(
	ctx context.Context,
	devsyConfig *config.Config,
	provider string,
) error {
	if err := checkNoPlatformInstance(devsyConfig, provider); err != nil {
		return err
	}

	return checkNoWorkspace(ctx, devsyConfig, provider)
}

func checkNoPlatformInstance(devsyConfig *config.Config, provider string) error {
	platformInstances, err := workspace.ListPlatformInstances(devsyConfig)
	if err != nil {
		return fmt.Errorf("list platform instances: %w", err)
	}
	for _, instance := range platformInstances {
		if instance.Provider == provider {
			return fmt.Errorf(
				"cannot delete provider %q, because it is connected to Platform instance %q. "+
					"Removing the Platform instance will automatically delete this provider",
				instance.Provider,
				instance.Host,
			)
		}
	}

	return nil
}

func checkNoWorkspace(ctx context.Context, devsyConfig *config.Config, provider string) error {
	workspaces, err := workspace.List(ctx, devsyConfig, true, platform.AllOwnerFilter)
	if err != nil {
		return err
	}
	for _, ws := range workspaces {
		if ws.Provider.Name == provider {
			return fmt.Errorf(
				"cannot delete provider %q, because workspace %q is still using it. "+
					"Delete the workspace %q before deleting the provider",
				ws.Provider.Name,
				ws.ID,
				ws.ID,
			)
		}
	}

	return nil
}

func DeleteProviderConfig(
	devsyConfig *config.Config,
	providerName string,
	ignoreNotFound bool,
) error {
	err := config.UpdateConfig(devsyConfig.DefaultContext, "", func(c *config.Config) error {
		if c.Current().DefaultProvider == providerName {
			c.Current().DefaultProvider = ""
		}
		delete(c.Current().Providers, providerName)
		return nil
	})
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	providerDir, err := provider2.GetProviderDir(devsyConfig.DefaultContext, providerName)
	if err != nil {
		return err
	}
	_, err = os.Stat(providerDir)
	if err != nil {
		if os.IsNotExist(err) {
			if ignoreNotFound {
				return nil
			}
			return fmt.Errorf("provider %q does not exist", providerName)
		}
		return err
	}
	err = os.RemoveAll(providerDir)
	if err != nil {
		return fmt.Errorf("delete provider dir: %w", err)
	}

	return nil
}
