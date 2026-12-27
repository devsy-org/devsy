package up

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/restricted"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

func (cmd *UpCmd) dispatchLimited(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*devcconfig.Result, error) {
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		return nil, err
	}
	if state == nil {
		return cmd.dispatchTrusted(ctx, devsyConfig, client)
	}
	restricted.WithholdCredentials(devsyConfig)
	restoreOptions := cmd.restrictForLimit(state)
	defer restoreOptions()

	if cmd.TrustCheckOnly || cmd.Prebuild {
		return cmd.dispatchTrusted(ctx, devsyConfig, client)
	}
	if err := netlimit.StartProxy(ctx, netlimit.CLI{Path: state.Docker}, state); err != nil {
		return nil, err
	}
	result, upErr := cmd.dispatchTrusted(ctx, devsyConfig, client)
	limitErr := restoreLimit(context.WithoutCancel(ctx), client, state)
	return result, errors.Join(upErr, limitErr)
}

func (cmd *UpCmd) restrictForLimit(state *netlimit.State) func() {
	previous, project := cmd.RestrictHostAccess, cmd.LimitedComposeProject
	if !previous {
		cmd.LimitedComposeProject = state.ComposeProject()
	}
	cmd.RestrictHostAccess = true
	return func() {
		cmd.RestrictHostAccess = previous
		cmd.LimitedComposeProject = project
	}
}

func restoreLimit(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
	if project := state.ComposeProject(); project != "" {
		compose := workspace2.ComposeLimit(client, netlimit.CLI{Path: state.Docker}, project)
		return compose.Restore(ctx, state)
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
