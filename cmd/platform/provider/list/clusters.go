package list

import (
	"context"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/internal/platformlist"
	"github.com/spf13/cobra"
)

// ClustersCmd holds the cmd flags.
type ClustersCmd struct {
	*flags.GlobalFlags
}

// NewClustersCmd creates a new command.
func NewClustersCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ClustersCmd{
		GlobalFlags: globalFlags,
	}
	return newProjectListCmd("clusters", "Lists clusters for the provider", cmd.Run)
}

func (cmd *ClustersCmd) Run(ctx context.Context) error {
	return runProjectList(ctx, func() string { return cmd.Config }, platformlist.Clusters)
}
