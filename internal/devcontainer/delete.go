package devcontainer

import (
	"context"
	"fmt"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

func (r *runner) Delete(ctx context.Context, options DeleteOptions) error {
	details, err := r.findTeardownContainer(ctx)
	if err != nil {
		return fmt.Errorf("find dev container: %w", err)
	}
	if details != nil {
		log.Debugf("deleting devcontainer: devcontainerID=%s", details.ID)
	}
	plan, err := r.deletePlan(ctx, details, options)
	if err != nil {
		return err
	}
	return plan.execute(ctx)
}

func (r *runner) cleanupImportedDevContainer() error {
	if r.workspaceConfig == nil ||
		r.workspaceConfig.Workspace == nil ||
		r.workspaceConfig.Workspace.Source.LocalFolder == "" {
		return nil
	}
	return CleanupImportedDevContainers(r.localWorkspaceFolder)
}

func (r *runner) Stop(ctx context.Context) error {
	containerDetails, err := r.driver.FindDevContainer(ctx, r.id)
	if err != nil {
		return fmt.Errorf("find dev container: %w", err)
	}
	if d, ok := r.driver.(driver.DockerHelperProvider); ok && !r.isImportedWorkspace() {
		limited, err := r.limitedCompose(ctx, containerDetails, "", d)
		if err != nil {
			return err
		}
		if limited.Name() != "" {
			return limited.Stop(ctx)
		}
	}
	return r.stopContainer(ctx, containerDetails)
}

func (r *runner) stopContainer(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
) error {
	if containerDetails == nil || containerDetails.State.Status != config.ContainerStatusRunning {
		return nil
	}

	isCompose, projectName := getDockerComposeProject(containerDetails)
	action := r.getShutdownAction(isCompose)

	switch action {
	case config.ShutdownActionNone:
		return nil
	case config.ShutdownActionStopCompose:
		if isCompose {
			return r.stopDockerCompose(ctx, projectName)
		}
		return r.driver.StopDevContainer(ctx, r.id)
	default:
		return r.driver.StopDevContainer(ctx, r.id)
	}
}

func (r *runner) getShutdownAction(isCompose bool) string {
	if r.workspaceConfig != nil &&
		r.workspaceConfig.LastDevContainerConfig != nil &&
		r.workspaceConfig.LastDevContainerConfig.Config != nil &&
		r.workspaceConfig.LastDevContainerConfig.Config.ShutdownAction != "" {
		return r.workspaceConfig.LastDevContainerConfig.Config.ShutdownAction
	}
	if isCompose {
		return config.ShutdownActionStopCompose
	}
	return config.ShutdownActionStopContainer
}

func getDockerComposeProject(containerDetails *config.ContainerDetails) (bool, string) {
	if projectName, ok := containerDetails.Config.Labels[pkgconfig.ComposeProjectLabel]; ok {
		return true, projectName
	}

	return false, ""
}
