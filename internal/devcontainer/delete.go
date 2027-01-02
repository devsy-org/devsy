package devcontainer

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/netlimit"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

func (r *runner) Delete(ctx context.Context, options DeleteOptions) error {
	details, err := r.findTeardownContainer(ctx)
	if err != nil {
		return fmt.Errorf("%w: find dev container: %w", ErrTeardownPreflight, err)
	}
	if details != nil {
		log.Debugf("deleting devcontainer: devcontainerID=%s", details.ID)
	}
	plan, err := r.deletePlan(ctx, details, options)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTeardownPreflight, err)
	}
	if err := plan.execute(ctx); err != nil {
		return err
	}
	removeGitWorktreePlaceholder(r.localWorkspaceFolder)
	return nil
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
		return r.stopManagedContainer(ctx, containerDetails, d)
	}
	return r.stopContainer(ctx, containerDetails)
}

func (r *runner) stopManagedContainer(
	ctx context.Context,
	details *config.ContainerDetails,
	d driver.DockerHelperProvider,
) error {
	project, err := r.inspectComposeProject(ctx, details, "", d)
	if err != nil {
		return err
	}
	if !project.limited &&
		r.getShutdownAction(project.members.Name() != "") == config.ShutdownActionNone {
		return nil
	}
	if err := r.verifyComposeMembers(project.members); err != nil {
		return err
	}
	if project.limited {
		if details == nil {
			return project.members.CheckMissingPrimary(ctx, netlimit.ComposeDeleteOptions{})
		}
		return project.members.Stop(ctx)
	}
	return r.stopContainer(ctx, details)
}

func (r *runner) stopContainer(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
) error {
	if containerDetails == nil {
		return nil
	}

	isCompose, projectName := getDockerComposeProject(containerDetails)
	action := r.getShutdownAction(isCompose)
	if action == config.ShutdownActionNone {
		return nil
	}
	if isCompose && action == config.ShutdownActionStopCompose {
		return r.stopDockerCompose(ctx, projectName)
	}
	if containerDetails.State.Status != config.ContainerStatusRunning {
		return nil
	}
	return r.driver.StopDevContainer(ctx, r.id)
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
