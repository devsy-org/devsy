package workspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/netlimit"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

var errNotLocalDocker = errors.New(
	"only workspaces in Docker or MicroSandbox on this computer can be limited for now",
)

type Limitable struct {
	Docker      netlimit.CLI
	Container   string
	Project     string
	Running     bool
	DownloadURL string
}

func FindLimitable(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) (Limitable, error) {
	var found Limitable
	full, ok := client.(client2.WorkspaceClient)
	if !ok {
		return found, errNotLocalDocker
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		return found, err
	}
	if !info.Agent.IsDockerDriver() || info.Agent.Local != config.BoolTrue {
		return found, errNotLocalDocker
	}
	found.Docker = netlimit.CLI{Path: info.Agent.Docker.Path}
	found.DownloadURL = info.Agent.DownloadURL
	runtime := NewDockerRuntime(client.WorkspaceConfig(), "")
	runtime.localAgentDataPath = &info.Agent.DataPath
	details, err := runtime.helper.FindDevContainer(
		ctx, []string{config.DevcontainerIDLabel + "=" +
			devcontainer.GetRunnerIDFromWorkspace(client.WorkspaceConfig())},
	)
	if err != nil {
		return found, fmt.Errorf("find the workspace container: %w", err)
	}
	if details != nil {
		found.Container = details.ID
		found.Project = details.Config.Labels[config.ComposeProjectLabel]
		found.Running = details.State.Status == devcconfig.ContainerStatusRunning
	}
	return found, nil
}

func DetectComposeLimit(ctx context.Context, client client2.BaseWorkspaceClient) (string, error) {
	full, ok := client.(client2.WorkspaceClient)
	if !ok || full.WorkspaceConfig() == nil {
		return "", nil
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil || info == nil {
		return "", err
	}
	return devcontainer.DetectLocalComposeLimit(ctx, info)
}

func ComposeLimit(
	client client2.BaseWorkspaceClient,
	docker netlimit.CLI,
	project string,
) netlimit.Compose {
	return netlimit.Compose{
		Docker:  docker,
		Project: project,
		Record:  netlimit.Record{Context: client.Context(), Workspace: client.Workspace()},
	}
}

func LiftLimit(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
	if project := state.ComposeProject(); project != "" {
		compose := ComposeLimit(client, netlimit.CLI{Path: state.Docker}, project)
		return compose.Lift(ctx, state)
	}
	found, err := FindLimitable(ctx, client)
	if err != nil {
		return err
	}
	if found.Container == "" {
		return netlimit.RemoveProxy(ctx, found.Docker, state)
	}
	if found.Running {
		return netlimit.Lift(ctx, found.Docker, state, found.Container)
	}
	return liftStoppedLimit(ctx, found, state)
}

func liftStoppedLimit(ctx context.Context, found Limitable, state *netlimit.State) error {
	if err := netlimit.CheckStart(ctx, found.Docker, found.Container); err != nil {
		return err
	}
	if _, err := found.Docker.Run(ctx, nil, "start", found.Container); err != nil {
		return fmt.Errorf("start the workspace: %w", err)
	}
	defer func() {
		_, _ = found.Docker.Run(context.WithoutCancel(ctx), nil, "stop", found.Container)
	}()
	return netlimit.Lift(ctx, found.Docker, state, found.Container)
}
