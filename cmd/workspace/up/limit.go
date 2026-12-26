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
	restricted.WithholdCredentials(devsyConfig)
	cmd.RestrictHostAccess = true

	wctx, upErr := cmd.executeDevsyUp(ctx, devsyConfig, client)
	if upErr == nil && (wctx == nil || cmd.Prebuild) {
		return wctx, nil
	}
	limitErr := restoreLimit(context.WithoutCancel(ctx), devsyConfig, client, state)
	if upErr != nil {
		return nil, upErr
	}
	return wctx, limitErr
}

func restoreLimit(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
	found, err := workspace2.FindLimitable(ctx, devsyConfig, client)
	if err != nil {
		return fmt.Errorf("limit the workspace again: %w", err)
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
