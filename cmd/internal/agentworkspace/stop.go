package agentworkspace

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

// StopCmd holds the cmd flags.
type StopCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo string
}

// NewStopCmd creates a new command.
func NewStopCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &StopCmd{GlobalFlags: flags}
	return newWorkspaceInfoCmd(
		"stop",
		"Stops a workspace on the remote server",
		&cmd.WorkspaceInfo,
		cmd.Run,
	)
}

func (cmd *StopCmd) Run(ctx context.Context) error {
	// get workspace
	shouldExit, workspaceInfo, err := agent.WriteWorkspaceInfo(
		cmd.WorkspaceInfo,
	)
	if err != nil {
		return fmt.Errorf("error parsing workspace info: %w", err)
	} else if shouldExit {
		return nil
	}

	// stop docker container
	err = stopContainer(ctx, workspaceInfo)
	if err != nil {
		return fmt.Errorf("stop container: %w", err)
	}

	return nil
}

func stopContainer(
	ctx context.Context,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) error {
	log.Debugf("stopping Devsy container")
	runner, err := CreateRunner(ctx, workspaceInfo)
	if err != nil {
		return err
	}

	err = runner.Stop(ctx)
	if err != nil {
		return err
	}
	log.Debugf("stopped Devsy container")

	return nil
}
