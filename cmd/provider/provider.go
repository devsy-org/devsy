package provider

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

// NewProviderCmd returns a new root command.
func NewProviderCmd(flags *flags.GlobalFlags) *cobra.Command {
	providerCmd := &cobra.Command{
		Use:   "provider",
		Short: "Manage providers",
	}

	providerCmd.AddCommand(NewAddCmd(flags))
	providerCmd.AddCommand(NewDeleteCmd(flags))
	providerCmd.AddCommand(NewGetCmd(flags))
	providerCmd.AddCommand(NewIconCmd(flags))
	providerCmd.AddCommand(NewInitCmd(flags))
	providerCmd.AddCommand(NewListCmd(flags))
	providerCmd.AddCommand(NewProfileCmd(flags))
	providerCmd.AddCommand(NewRenameCmd(flags))
	providerCmd.AddCommand(NewSetCmd(flags))
	providerCmd.AddCommand(NewSetSourceCmd(flags))
	providerCmd.AddCommand(NewUseCmd(flags))
	providerCmd.AddCommand(NewVersionsCmd(flags))
	providerCmd.AddCommand(NewRollbackCmd(flags))
	return providerCmd
}
