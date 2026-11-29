package list

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/internal/platformlist"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/spf13/cobra"
)

// ProjectsCmd holds the cmd flags.
type ProjectsCmd struct {
	*flags.GlobalFlags
}

// NewProjectsCmd creates a new command.
func NewProjectsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ProjectsCmd{
		GlobalFlags: globalFlags,
	}
	c := &cobra.Command{
		Use:   "projects",
		Short: "Lists projects for the provider",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	return c
}

func (cmd *ProjectsCmd) Run(ctx context.Context) error {
	baseClient, err := client.InitClientFromPath(ctx, cmd.Config)
	if err != nil {
		return err
	}

	projectList, err := platformlist.Projects(ctx, baseClient)
	if err != nil {
		return err
	}

	out, err := json.Marshal(projectList.Items)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintln(os.Stdout, string(out))

	return nil
}
