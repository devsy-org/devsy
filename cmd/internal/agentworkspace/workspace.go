package agentworkspace

import (
	"context"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/inworkspace"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

// NewWorkspaceCmd returns a new command.
func NewWorkspaceCmd(flags *flags.GlobalFlags) *cobra.Command {
	workspaceCmd := &cobra.Command{
		Use:   "workspace",
		Short: "Workspace commands",
	}

	workspaceCmd.AddCommand(NewUpCmd(flags))
	workspaceCmd.AddCommand(NewDeleteCmd(flags))
	workspaceCmd.AddCommand(NewStopCmd(flags))
	workspaceCmd.AddCommand(NewStatusCmd(flags))
	workspaceCmd.AddCommand(NewUpdateConfigCmd(flags))
	workspaceCmd.AddCommand(NewBuildCmd(flags))
	workspaceCmd.AddCommand(NewLogsDaemonCmd(flags))
	inworkspace.AddWorkspaceCommands(workspaceCmd, flags)
	workspaceCmd.AddCommand(NewLogsCmd(flags))
	workspaceCmd.AddCommand(NewCleanCmd(flags))
	return workspaceCmd
}

func newWorkspaceInfoCmd(
	use, short string,
	workspaceInfo *string,
	run func(context.Context) error,
) *cobra.Command {
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return run(cobraCmd.Context())
		},
	}
	cliflags.Add(
		c,
		cliflags.String(workspaceInfo, names.WorkspaceInfo, "", "The workspace info"),
	)
	_ = c.MarkFlagRequired(names.WorkspaceInfo)
	return c
}
