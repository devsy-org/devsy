package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/core"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// StatusCmd holds the cmd flags.
type StatusCmd struct {
	*flags.GlobalFlags
	client2.StatusOptions

	Timeout  string
	Recovery bool
}

// NewStatusCmd creates a new command.
func NewStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &StatusCmd{
		GlobalFlags: globalFlags,
	}
	statusCmd := &cobra.Command{
		Use:   "status [flags] [workspace-path|workspace-name]",
		Short: "Show workspace status",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.execute(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}

	cliflags.Add(statusCmd,
		cliflags.Bool(&cmd.ContainerStatus, names.ContainerStatus, true,
			"If enabled shows the workspace container status as well"),
		cliflags.String(&cmd.Timeout, names.Timeout, "30s",
			"The timeout to wait until the status can be retrieved"),
		cliflags.Bool(&cmd.Recovery, names.Recovery, false,
			"Include whether the running container is a recovery container "+
				"(JSON output only)"),
	)
	return statusCmd
}

// Run runs the command logic.
func (cmd *StatusCmd) Run(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) error {
	// parse timeout
	if cmd.Timeout != "" {
		duration, err := time.ParseDuration(cmd.Timeout)
		if err != nil {
			return fmt.Errorf("parse --timeout: %w", err)
		}

		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, duration)
		defer cancel()
	}

	workspaceStatus, err := core.Status(ctx, client, core.StatusOptions{
		StatusOptions: cmd.StatusOptions,
		Recovery:      cmd.Recovery,
	})
	if err != nil {
		return err
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	switch mode {
	case output.ModePlain:
		_, _ = fmt.Fprintln(os.Stdout, workspaceStatus.State)
	case output.ModeJSON:
		out, err := json.Marshal(&workspaceStatus)
		if err != nil {
			return err
		}

		_, _ = fmt.Fprint(os.Stdout, string(out))
	}

	return nil
}

func (cmd *StatusCmd) execute(ctx context.Context, args []string) error {
	if _, err := clientimplementation.DecodeOptionsFromEnv(
		config.EnvFlagsStatus, &cmd.StatusOptions,
	); err != nil {
		return fmt.Errorf("decode status options: %w", err)
	}
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        args,
		Owner:       cmd.Owner,
	})
	if err != nil {
		return err
	}
	return cmd.Run(ctx, client)
}
