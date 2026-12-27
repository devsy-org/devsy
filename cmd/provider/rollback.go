package provider

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

func NewRollbackCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "rollback [name]",
		Short: "Go back to the provider version used before the last update",
		Long: "Go back to the provider version used before the last update and pin it.\n" +
			"Workspaces and options are kept. Run it again to return to the newer version.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
			if err != nil {
				return err
			}
			name, err := resolveProviderName(args, devsyConfig.Current().DefaultProvider)
			if err != nil {
				return err
			}
			unlock, err := provider2.LockProvider(devsyConfig.DefaultContext, name)
			if err != nil {
				return err
			}
			defer unlock()

			devsyConfig, err = config.LoadConfig(devsyConfig.DefaultContext, globalFlags.Provider)
			if err != nil {
				return err
			}
			from, to, err := workspace.RollbackProvider(cobraCmd.Context(), devsyConfig, name)
			if err != nil {
				return err
			}
			log.Infof("provider %s went back from %s to %s and is pinned there", name, from, to)
			return nil
		},
	}
}
