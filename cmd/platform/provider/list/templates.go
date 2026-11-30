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

// TemplatesCmd holds the cmd flags.
type TemplatesCmd struct {
	*flags.GlobalFlags
}

// NewTemplatesCmd creates a new command.
func NewTemplatesCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &TemplatesCmd{
		GlobalFlags: globalFlags,
	}
	c := &cobra.Command{
		Use:   "templates",
		Short: "Lists templates for the provider",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	return c
}

func (cmd *TemplatesCmd) Run(ctx context.Context) error {
	projectName := os.Getenv(platform.ProjectEnv)
	if projectName == "" {
		return fmt.Errorf("%s environment variable is empty", platform.ProjectEnv)
	}

	baseClient, err := client.InitClientFromPath(ctx, cmd.Config)
	if err != nil {
		return err
	}

	templates, err := platformlist.Templates(ctx, baseClient, projectName)
	if err != nil {
		return err
	}

	out, err := json.Marshal(templates)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(os.Stdout, string(out))

	return nil
}
