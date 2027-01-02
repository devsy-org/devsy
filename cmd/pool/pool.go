package pool

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

func NewPoolCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pool",
		Short: "Manage pools of agent workspaces (experimental, Linux only)",
	}
	cmd.AddCommand(newSchemaCmd())
	cmd.AddCommand(NewValidateCmd(globalFlags))
	cmd.AddCommand(NewAuditCmd())
	cmd.AddCommand(NewUpCmd(globalFlags))
	cmd.AddCommand(newBuildCmd())
	cmd.AddCommand(newRunCmd(&globalFlags.ResultFormat))
	cmd.AddCommand(newLogsCmd())
	addSessionCommands(cmd, &globalFlags.ResultFormat)
	cmd.AddCommand(newWaitCmd(&globalFlags.ResultFormat))
	return cmd
}
