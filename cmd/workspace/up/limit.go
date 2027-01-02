package up

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/restricted"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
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
	if state != nil && state.ComposeProject() != "" {
		cmd.LimitedComposeProject = state.ComposeProject()
	}
	if state == nil && cmd.LimitedComposeProject == "" {
		return cmd.dispatchTrusted(ctx, devsyConfig, client)
	}
	restricted.WithholdCredentials(devsyConfig)
	previous := cmd.RestrictHostAccess
	cmd.restrictForLimit()
	defer func() { cmd.RestrictHostAccess = previous }()
	return cmd.runLimited(ctx, devsyConfig, client, state)
}

func (cmd *UpCmd) runLimited(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) (*devcconfig.Result, error) {
	if cmd.LimitedComposeProject != "" {
		if devcontainer.ChangesLimitedWorkspace(cmd.CLIOptions) {
			return nil, netlimit.ErrLimitedChange
		}
		return cmd.dispatchTrusted(ctx, devsyConfig, client)
	}
	if devcontainer.ChangesLimitedWorkspace(cmd.CLIOptions) {
		return nil, netlimit.ErrLimitedChange
	}
	if cmd.TrustCheckOnly {
		return cmd.dispatchTrusted(ctx, devsyConfig, client)
	}
	if state.Sandbox {
		return cmd.runLimitedSandbox(ctx, devsyConfig, client, state)
	}
	if err := reachLimitedMachine(ctx, client, state); err != nil {
		return nil, err
	}
	if err := requireLimitedContainer(ctx, client); err != nil {
		return nil, err
	}
	docker := workspace2.DockerFor(client, state)
	if err := netlimit.StartProxy(ctx, docker, state); err != nil {
		return nil, err
	}
	result, upErr := cmd.dispatchTrusted(ctx, devsyConfig, client)
	limitErr := restoreLimit(context.WithoutCancel(ctx), client, state)
	return result, errors.Join(upErr, limitErr)
}

// reachLimitedMachine starts a stopped machine before Devsy asks its Docker
// about the limit.
func reachLimitedMachine(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
	full, ok := client.(client2.WorkspaceClient)
	if !state.Remote || !ok {
		return nil
	}
	return clientimplementation.StartExistingWait(ctx, full)
}

func requireLimitedContainer(ctx context.Context, client client2.BaseWorkspaceClient) error {
	found, err := workspace2.FindLimitable(ctx, client)
	if err != nil {
		return fmt.Errorf("find the limited workspace: %w", err)
	}
	if found.Container == "" {
		return errors.New(
			"the limited workspace has no dev container to start; remove the limit first",
		)
	}
	return nil
}

func (cmd *UpCmd) detectComposeLimit(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) error {
	project, err := workspace2.DetectComposeLimit(ctx, client)
	if err != nil {
		return err
	}
	cmd.LimitedComposeProject = project
	if !devcontainer.ChangesLimitedWorkspace(cmd.CLIOptions) {
		return nil
	}
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		return err
	}
	if project != "" || state != nil {
		return netlimit.ErrLimitedChange
	}
	return nil
}

func (cmd *UpCmd) restrictForLimit() {
	cmd.GPGAgentForwarding = false
	cmd.SSHAuthSockID = ""
	cmd.GitSSHSigningKey = ""
	cmd.RestrictHostAccess = true
}

func restoreLimit(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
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

func (cmd *UpCmd) runLimitedSandbox(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) (*devcconfig.Result, error) {
	routes, err := netlimit.Routes(state.Keys,
		secretstore.LimitKeys(devsyConfig, client.Context()))
	if err != nil {
		return nil, err
	}
	sandbox, err := workspace2.FindSandbox(ctx, client)
	if err != nil {
		return nil, err
	}
	if sandbox == nil {
		return nil, errors.New("the limited sandbox can no longer be found; remove the limit first")
	}
	if err := sandbox.Limit(ctx, state, routes); err != nil {
		return nil, fmt.Errorf("limit the workspace again: %w", err)
	}
	result, upErr := cmd.dispatchTrusted(ctx, devsyConfig, client)
	return result, errors.Join(upErr, sandbox.Enter(context.WithoutCancel(ctx), state))
}
