package hooktarget

import (
	"context"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

type Target struct {
	details config.ContainerDetails
	env     []string
}

type inspection struct {
	config.ContainerDetails
	Config inspectionConfig
}

type inspectionConfig struct {
	config.ContainerDetailsConfig
	Env []string
}

func Inspect(ctx context.Context, helper *docker.DockerHelper, id string) (*Target, error) {
	var containers []inspection
	if err := helper.Inspect(ctx, []string{id}, "container", &containers); err != nil {
		return nil, fmt.Errorf("inspect container %s: %w", id, err)
	}
	if len(containers) == 0 {
		return nil, fmt.Errorf("container %s not found", id)
	}

	container := &containers[0]
	if status := container.State.Status; status != config.ContainerStatusRunning {
		return nil, fmt.Errorf("container %s is not running (status: %s)", id, status)
	}
	container.ContainerDetails.Config = container.Config.ContainerDetailsConfig
	return &Target{details: container.ContainerDetails, env: container.Config.Env}, nil
}

func (t *Target) Resolve(merged *config.MergedDevContainerConfig) (*config.Result, error) {
	for _, value := range merged.RemoteEnv {
		if value == nil || !strings.Contains(*value, "${containerEnv:") {
			continue
		}
		var resolved map[string]*string
		if err := config.SubstituteContainerEnv(
			config.ListToObject(t.env),
			merged.RemoteEnv,
			&resolved,
		); err != nil {
			return nil, fmt.Errorf("resolve remote environment: %w", err)
		}
		merged.RemoteEnv = resolved
		break
	}
	return &config.Result{ContainerDetails: &t.details, MergedConfig: merged}, nil
}
