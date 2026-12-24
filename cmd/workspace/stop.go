package workspace

import (
	"context"
	"os"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/core"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/status"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// StopCmd holds the destroy cmd flags.
type StopCmd struct {
	*flags.GlobalFlags
	client2.StopOptions
	quiescer    workspace2.UpTaskQuiescer
	stillWanted func() error
}

// NewStopCmd creates a new destroy command.
func NewStopCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &StopCmd{
		GlobalFlags: flags,
	}
	stopCmd := &cobra.Command{
		Use:   "stop [flags] [workspace-path|workspace-name]",
		Short: "Stop a workspace",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.runArgs(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}

	return stopCmd
}

// Run runs the command logic.
func (cmd *StopCmd) Run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	reporter, err := cmd.newStatusReporter()
	if err != nil {
		return err
	}
	return cmd.runOperation(ctx, reporter, devsyConfig, client)
}

func (cmd *StopCmd) runArgs(ctx context.Context, args []string) error {
	reporter, err := cmd.newStatusReporter()
	if err != nil {
		return err
	}
	ctx = status.WithReporter(ctx, reporter)
	var devsyConfig *config.Config
	var client client2.BaseWorkspaceClient
	err = status.RunStep(
		ctx, status.PhaseStoppingWorkspace, "Loading workspace",
		func(ctx context.Context) error {
			var err error
			devsyConfig, err = config.LoadConfig(cmd.Context, cmd.Provider)
			if err != nil {
				return err
			}
			client, err = workspace2.Get(ctx, workspace2.GetOptions{
				DevsyConfig: devsyConfig, Args: args, Owner: cmd.Owner,
			})
			return err
		},
	)
	if err != nil {
		return err
	}
	return cmd.runOperation(ctx, reporter, devsyConfig, client)
}

func (cmd *StopCmd) newStatusReporter() (status.Reporter, error) {
	return newWorkspaceStatusReporter(
		cmd.ResultFormat, os.Stdout, log.InfoEnabled(), cmd.NoStatus,
	)
}

func (cmd *StopCmd) runOperation(
	ctx context.Context,
	reporter status.Reporter,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	return core.Stop(ctx, core.StopRequest{
		Config:      devsyConfig,
		Client:      client,
		Reporter:    reporter,
		StopOptions: cmd.stopOptions(),
	})
}

func (cmd *StopCmd) run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	return core.StopWorkspace(ctx, devsyConfig, client, cmd.stopOptions())
}

func (cmd *StopCmd) stopOptions() core.StopOptions {
	return core.StopOptions{
		Owner:       cmd.Owner,
		Quiescer:    cmd.quiescer,
		StillWanted: cmd.stillWanted,
	}
}
