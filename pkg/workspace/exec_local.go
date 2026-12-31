package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/agent"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func resolveExecContainer(
	ctx context.Context,
	runtime ContainerRuntime,
	workspace *provider.Workspace,
	extraLabels []string,
) (*devcconfig.ContainerDetails, *devcconfig.Result, error) {
	if docker, ok := runtime.(*DockerRuntime); ok && docker.localAgentDataPath != nil {
		labels, err := agent.ReadWorkspaceIDLabels(workspace, *docker.localAgentDataPath)
		if err != nil {
			return nil, nil, err
		}
		if len(labels) > 0 || workspace.Source.Container != "" {
			result, findErr := docker.findCustomExecContainer(ctx, workspace, labels, extraLabels)
			if findErr != nil {
				return nil, nil, findErr
			}
			return result.ContainerDetails, result, nil
		}
	}

	container, err := findWorkspaceContainer(ctx, runtime, workspace, extraLabels)
	if err != nil {
		return nil, nil, err
	}
	return container, LoadExecResult(workspace, container), nil
}

func (r *DockerRuntime) findCustomExecContainer(
	ctx context.Context,
	workspace *provider.Workspace,
	identity, extraLabels []string,
) (*devcconfig.Result, error) {
	result, err := provider.LoadWorkspaceResult(workspace.Context, workspace.ID)
	if err != nil {
		return nil, fmt.Errorf("load workspace result: %w", err)
	}
	saved, err := savedExecContainer(result)
	if err != nil {
		return nil, err
	}

	source := cmp.Or(workspace.Source.Container, saved.ID)
	container, err := r.helper.FindContainerByID(ctx, []string{source})
	if err != nil {
		return nil, fmt.Errorf("inspect saved workspace container: %w", err)
	}
	container, err = checkRunningContainer(workspace.ID, container)
	if err != nil {
		return nil, err
	}
	if container.ID != saved.ID {
		return nil, errors.New("workspace container does not match the saved container ID")
	}
	if err := devcconfig.RequireContainerLabels(container, identity, extraLabels); err != nil {
		return nil, err
	}
	result.ContainerDetails = container
	return result, nil
}
