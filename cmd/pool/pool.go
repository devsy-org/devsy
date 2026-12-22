package pool

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

func NewPoolCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pool",
		Short: "Manage pools of agent workspaces",
		// Hidden until pools can run devcontainers that use features or a
		// Dockerfile. Delete this line to list the command again.
		Hidden: true,
	}
	cmd.AddCommand(NewValidateCmd(globalFlags))
	cmd.AddCommand(NewAuditCmd())
	cmd.AddCommand(NewUpCmd())
	cmd.AddCommand(newRunCmd())
	return cmd
}
