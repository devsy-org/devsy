package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"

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
		labels, err := readExecIdentity(workspace, *docker.localAgentDataPath)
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

func readExecIdentity(workspace *provider.Workspace, agentDir string) ([]string, error) {
	info, err := agent.ReadExistingAgentWorkspaceInfo(agentDir, workspace.Context, workspace.ID)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, agent.ErrFindAgentHomeDir) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspace identity: %w", err)
	}
	labels := info.ExecIDLabels
	if len(labels) > 0 && !matchesAgentExecWorkspace(info.Workspace, workspace) {
		return nil, errors.New(
			"saved agent identity does not match the workspace; run workspace up first",
		)
	}
	return labels, nil
}

func matchesAgentExecWorkspace(saved, current *provider.Workspace) bool {
	return saved != nil && saved.UID == current.UID &&
		saved.ID == current.ID && saved.Context == current.Context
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
	if err := requireExecLabels(container, identity, extraLabels); err != nil {
		return nil, err
	}
	result.ContainerDetails = container
	return result, nil
}
