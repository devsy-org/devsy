package workspace

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type ExpireCmd struct {
	*flags.GlobalFlags
	After    time.Duration
	OnExpiry string
}

func NewExpireCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ExpireCmd{GlobalFlags: globalFlags}
	expireCmd := &cobra.Command{
		Use:   "expire <workspace> --expires-after DURATION",
		Short: "Set when a workspace expires without starting it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.run(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(globalFlags),
	}
	cliflags.Add(
		expireCmd,
		cliflags.Duration(
			&cmd.After,
			names.ExpiresAfter,
			0,
			"How long from now the workspace expires",
		),
		cliflags.String(&cmd.OnExpiry, names.OnExpiry, "",
			"What happens when it expires: stop or delete"),
	)
	_ = expireCmd.MarkFlagRequired(names.ExpiresAfter)
	return expireCmd
}

func (cmd *ExpireCmd) run(ctx context.Context, args []string) error {
	if cmd.After <= 0 {
		return errors.New("--expires-after must be a positive duration")
	}
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: devsyConfig, Args: args, Owner: cmd.Owner,
	})
	if err != nil {
		return err
	}
	workspace := client.WorkspaceConfig()
	if workspace.IsPlatform() {
		return errors.New("platform workspaces do not support expiry")
	}
	return workspace2.SetExpiry(ctx, workspace, workspace2.ExpiryRequest{
		After: cmd.After, OnExpiry: cmd.OnExpiry,
	})
}
