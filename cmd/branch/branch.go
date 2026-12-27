package branch

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/land"
	"github.com/spf13/cobra"
)

func NewBranchCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	branchCmd := &cobra.Command{
		Use:   "branch",
		Short: "Combine work on shared branches (experimental)",
	}
	branchCmd.AddCommand(land.NewMergeCmd(globalFlags))
	return branchCmd
}
