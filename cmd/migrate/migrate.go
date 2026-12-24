package migrate

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

func NewMigrateCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	migrateCmd := &cobra.Command{
		Use:   "migrate",
		Short: "Bring over the setup of another tool",
	}
	migrateCmd.AddCommand(newDevPodCmd(globalFlags))
	return migrateCmd
}
