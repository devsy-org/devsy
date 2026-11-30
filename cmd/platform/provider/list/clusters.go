package list

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/internal/platformlist"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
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
	c := &cobra.Command{
		Use:   "clusters",
		Short: "Lists clusters for the provider",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	return c
}

func (cmd *ClustersCmd) Run(ctx context.Context) error {
	projectName := os.Getenv(platform.ProjectEnv)
	if projectName == "" {
		return fmt.Errorf("%s environment variable is empty", platform.ProjectEnv)
	}

	baseClient, err := client.InitClientFromPath(ctx, cmd.Config)
	if err != nil {
		return err
	}

	clustersList, err := platformlist.Clusters(ctx, baseClient, projectName)
	if err != nil {
		return err
	}

	out, err := json.Marshal(clustersList)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(os.Stdout, string(out))

	return nil
}
