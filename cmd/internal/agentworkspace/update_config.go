package agentworkspace

import (
	"context"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/spf13/cobra"
)

// UpdateConfigCmd holds the cmd flags.
type UpdateConfigCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo string
}

// NewUpdateConfigCmd creates a new command.
func NewUpdateConfigCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &UpdateConfigCmd{GlobalFlags: flags}
	return newWorkspaceInfoCmd(
		"update-config",
		"Updates the workspace config",
		&cmd.WorkspaceInfo,
		cmd.Run,
	)
}

func (cmd *UpdateConfigCmd) Run(ctx context.Context) error {
	// write workspace info
	shouldExit, _, err := agent.WriteWorkspaceInfo(cmd.WorkspaceInfo)
	if err != nil {
		return err
	} else if shouldExit {
		return nil
	}

	return nil
}
