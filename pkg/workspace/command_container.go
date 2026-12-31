package workspace

import (
	"context"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/client"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

type CommandContainer struct {
	ID     string
	Result *devcconfig.Result
}

func ResolveCommandContainer(
	ctx context.Context,
	runtime ContainerRuntime,
	ws *provider.Workspace,
	labels []string,
) (CommandContainer, error) {
	if local, ok := runtime.(*DockerRuntime); ok && local.localAgentDataPath != nil &&
		ws.Source.Container == "" {
		details, result, err := resolveExecContainer(ctx, local, ws, labels)
		if err != nil {
			return CommandContainer{}, err
		}
		return CommandContainer{ID: details.ID, Result: result}, nil
	}
	details, err := runtime.FindRunning(ctx, devcontainer.GetRunnerIDFromWorkspace(ws), labels)
	if err != nil {
		return CommandContainer{}, err
	}
	return CommandContainer{ID: details.ID, Result: LoadExecResult(ws, details)}, nil
}

type ReplayTarget struct {
	CommandContainer
	Helper *docker.DockerHelper
}

func ResolveReplayTarget(
	ctx context.Context,
	workspaceClient client.BaseWorkspaceClient,
	override string,
	labels []string,
) (ReplayTarget, error) {
	runtime, err := replayRuntime(workspaceClient, override)
	if err != nil {
		return ReplayTarget{}, err
	}
	container, err := ResolveCommandContainer(
		ctx,
		runtime,
		workspaceClient.WorkspaceConfig(),
		labels,
	)
	if err != nil {
		return ReplayTarget{}, err
	}
	if local, ok := runtime.(*DockerRuntime); ok {
		return ReplayTarget{CommandContainer: container, Helper: local.helper}, nil
	}
	helper := &docker.DockerHelper{
		DockerCommand: runtime.Command(),
		Environment:   runtime.Environment(),
	}
	return ReplayTarget{CommandContainer: container, Helper: helper}, nil
}

func replayRuntime(
	workspaceClient client.BaseWorkspaceClient,
	override string,
) (CommandRuntime, error) {
	ws := workspaceClient.WorkspaceConfig()
	full, ok := workspaceClient.(client.WorkspaceClient)
	if !ok || ws.Source.Container != "" {
		return NewContainerRuntime(ws, override)
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		return nil, err
	}
	return localWorkspaceRuntime(ws, info.Agent, override)
}
