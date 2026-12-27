package up

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/restricted"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

func (cmd *UpCmd) executeLimitedUp(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*workspaceContext, error) {
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		return nil, err
	}
	if state == nil {
		return cmd.executeDevsyUp(ctx, devsyConfig, client)
	}
	if err := netlimit.StartProxy(ctx, netlimit.CLI{Path: state.Docker}, state); err != nil {
		return nil, err
	}
	restricted.WithholdCredentials(devsyConfig)
	cmd.RestrictHostAccess = true

	wctx, upErr := cmd.executeDevsyUp(ctx, devsyConfig, client)
	if upErr == nil && (wctx == nil || cmd.Prebuild) {
		return wctx, nil
	}
	limitErr := restoreLimit(context.WithoutCancel(ctx), client)
	if upErr != nil {
		return nil, errors.Join(upErr, limitErr)
	}
	return wctx, limitErr
}

func restoreLimit(ctx context.Context, client client2.BaseWorkspaceClient) error {
	if err := client.Lock(ctx); err != nil {
		return err
	}
	defer client.Unlock()
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil || state == nil {
		return err
	}
	found, err := workspace2.FindLimitable(ctx, client)
	if err != nil {
		return fmt.Errorf("limit the workspace again: %w", err)
	}
	if !found.Running {
		return errors.New("limit the workspace again: it is not running")
	}
	if err := netlimit.Attach(ctx, found.Docker, state, found.Container); err != nil {
		_, stopErr := found.Docker.Run(ctx, nil, "stop", found.Container)
		return errors.Join(
			fmt.Errorf(
				"the workspace was stopped because its limit could not be restored: %w",
				err,
			),
			stopErr,
		)
	}
	return state.Save(client.Context(), client.Workspace())
}
