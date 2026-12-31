package docker

import (
	"context"
	"errors"
	"fmt"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func (d *dockerDriver) findOwnedContainer(
	ctx context.Context,
	workspaceID string,
) (*config.ContainerDetails, error) {
	ids, err := d.Docker.FindContainer(ctx, d.IDLabels)
	if err != nil {
		return nil, fmt.Errorf("find containers by --id-label: %w", err)
	}
	var containers []config.ContainerDetails
	if len(ids) != 0 {
		containers, err = d.Docker.InspectContainers(ctx, ids)
		if err != nil {
			return nil, err
		}
	}
	return d.selectOwnedContainer(workspaceID, containers)
}

func (d *dockerDriver) selectOwnedContainer(
	workspaceID string,
	containers []config.ContainerDetails,
) (*config.ContainerDetails, error) {
	var selected *config.ContainerDetails
	var foreign bool
	for i := range containers {
		candidate := &containers[i]
		if candidate.State.Status == config.ContainerStatusRemoving {
			continue
		}
		if !d.ownsContainer(workspaceID, candidate) {
			foreign = true
			continue
		}
		if err := config.RequireContainerLabels(candidate, d.IDLabels); err != nil {
			return nil, err
		}
		if selected != nil {
			return nil, errors.New(
				"multiple workspace containers match --id-label; check Docker before retrying",
			)
		}
		selected = candidate
	}
	if selected == nil && foreign {
		return nil, errors.New(
			"no matching container belongs to this workspace; check Docker or choose unique --id-label values",
		)
	}
	return selected, nil
}

func (d *dockerDriver) ownsContainer(workspaceID string, candidate *config.ContainerDetails) bool {
	if owner, marked := candidate.Config.Labels[pkgconfig.DockerWorkspaceIDLabel]; marked {
		return owner == workspaceID
	}
	return d.lifecycleContainerID != "" && candidate.ID == d.lifecycleContainerID
}
