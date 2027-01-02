package workspace

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/spf13/cobra"
)

// NewWorkspaceCmd builds the 'devsy workspace' parent command.
func NewWorkspaceCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "workspace",
		Aliases: []string{"ws"},
		Short:   "Manage devcontainer workspaces",
	}
	cmd.AddCommand(up.NewUpCmd(globalFlags))
	cmd.AddCommand(NewStopCmd(globalFlags))
	cmd.AddCommand(NewPruneCmd(globalFlags))
	cmd.AddCommand(NewExpireCmd(globalFlags))
	cmd.AddCommand(NewDeleteCmd(globalFlags))
	cmd.AddCommand(NewSSHCmd(globalFlags))
	cmd.AddCommand(NewExecCmd(globalFlags))
	cmd.AddCommand(NewLimitCmd(globalFlags))
	cmd.AddCommand(NewListCmd(globalFlags))
	cmd.AddCommand(NewStatusCmd(globalFlags))
	cmd.AddCommand(newSetupStatusCmd(globalFlags))
	cmd.AddCommand(NewEventsCmd(globalFlags))
	cmd.AddCommand(NewWatchCmd(globalFlags))
	cmd.AddCommand(NewDescribeCmd(globalFlags))
	cmd.AddCommand(NewLogsCmd(globalFlags))
	cmd.AddCommand(NewBuildCmd(globalFlags))
	cmd.AddCommand(NewRenameCmd(globalFlags))
	cmd.AddCommand(NewMoveCmd(globalFlags))
	cmd.AddCommand(newForkCmd(globalFlags))
	cmd.AddCommand(NewEditCmd(globalFlags))
	cmd.AddCommand(NewSetIDECmd(globalFlags))
	cmd.AddCommand(NewExportCmd(globalFlags))
	cmd.AddCommand(NewImportCmd(globalFlags))
	cmd.AddCommand(NewTroubleshootCmd(globalFlags))
	cmd.AddCommand(NewTaskCmd(globalFlags))
	cmd.AddCommand(NewAddressesCmd(globalFlags))
	cmd.AddCommand(NewDesktopCmd(globalFlags))
	return cmd
}
