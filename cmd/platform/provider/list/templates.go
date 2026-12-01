package list

import (
	"context"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/internal/platformlist"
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
	return newProjectListCmd("templates", "Lists templates for the provider", cmd.Run)
}

func (cmd *TemplatesCmd) Run(ctx context.Context) error {
	return runProjectList(ctx, func() string { return cmd.Config }, platformlist.Templates)
}
