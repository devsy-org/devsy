package agentworkspace

import (
	"context"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/client"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/spf13/cobra"
)

// StatusCmd holds the cmd flags.
type StatusCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo string
}

// NewStatusCmd creates a new command.
func NewStatusCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &StatusCmd{GlobalFlags: flags}
	return newWorkspaceInfoCmd(
		"status",
		"Print the status of a remote container",
		&cmd.WorkspaceInfo,
		cmd.Run,
	)
}

func (cmd *StatusCmd) Run(ctx context.Context) error {
	// get workspace
	shouldExit, workspaceInfo, err := agent.WorkspaceInfo(cmd.WorkspaceInfo)
	if err != nil {
		return err
	} else if shouldExit {
		return nil
	}

	// create runner
	runner, err := CreateRunner(ctx, workspaceInfo)
	if err != nil {
		return err
	}

	// find dev container
	containerDetails, err := runner.Find(ctx)
	if err != nil {
		return err
	} else if containerDetails == nil {
		_, _ = fmt.Fprint(os.Stdout, client.StatusNotFound)
		return nil
	}

	// is running?
	switch containerDetails.State.Status {
	case config2.ContainerStatusRunning:
		_, _ = fmt.Fprint(os.Stdout, client.StatusRunning)
		return nil
	case config2.ContainerStatusExited, config2.ContainerStatusCreated:
		_, _ = fmt.Fprint(os.Stdout, client.StatusStopped)
		return nil
	}

	_, _ = fmt.Fprint(os.Stdout, client.StatusBusy)
	return nil
}
