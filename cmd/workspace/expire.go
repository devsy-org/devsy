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
	Extend   time.Duration
	OnExpiry string
}

func NewExpireCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ExpireCmd{GlobalFlags: globalFlags}
	expireCmd := &cobra.Command{
		Use:   "expire <workspace> (--expires-after DURATION | --extend DURATION)",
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
		cliflags.Duration(
			&cmd.Extend,
			names.Extend,
			0,
			"How much time to add to the current expiry",
		),
		cliflags.String(&cmd.OnExpiry, names.OnExpiry, "",
			"What happens when it expires: stop or delete"),
	)
	expireCmd.MarkFlagsOneRequired(names.ExpiresAfter, names.Extend)
	expireCmd.MarkFlagsMutuallyExclusive(names.ExpiresAfter, names.Extend)
	return expireCmd
}

func (cmd *ExpireCmd) run(ctx context.Context, args []string) error {
	if cmd.After <= 0 && cmd.Extend <= 0 {
		return errors.New("--expires-after and --extend take a positive duration")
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
		After: cmd.After, Extend: cmd.Extend, OnExpiry: cmd.OnExpiry,
	})
}
