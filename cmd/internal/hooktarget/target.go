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
	if needsContainerEnv(merged.RemoteEnv) {
		resolved, err := t.expand(merged.RemoteEnv)
		if err != nil {
			return nil, err
		}
		merged.RemoteEnv = resolved
	}
	return &config.Result{ContainerDetails: &t.details, MergedConfig: merged}, nil
}

func needsContainerEnv(env map[string]*string) bool {
	for _, value := range env {
		if value != nil && strings.Contains(*value, "${containerEnv:") {
			return true
		}
	}
	return false
}

func (t *Target) expand(env map[string]*string) (map[string]*string, error) {
	var resolved map[string]*string
	if err := config.SubstituteContainerEnv(
		config.ListToObject(t.env),
		env,
		&resolved,
	); err != nil {
		return nil, fmt.Errorf("resolve remote environment: %w", err)
	}
	return resolved, nil
}

func ApplyOverride(
	ctx context.Context,
	helper *docker.DockerHelper,
	result *config.Result,
	path string,
) error {
	extra, err := config.ParseDevContainerJSONFile(ctx, path)
	if err != nil {
		return err
	}
	if needsContainerEnv(extra.RemoteEnv) {
		target, err := Inspect(ctx, helper, result.ContainerDetails.ID)
		if err != nil {
			return err
		}
		extra.RemoteEnv, err = target.expand(extra.RemoteEnv)
		if err != nil {
			return err
		}
	}
	config.MergeExtraRemoteEnvConfig(result.MergedConfig, extra)
	return nil
}
