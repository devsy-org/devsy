package workspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/netlimit"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

var errNotLocalDocker = errors.New(
	"only workspaces that run in Docker on this computer can be limited for now",
)

type Limitable struct {
	Docker      netlimit.CLI
	Container   string
	DownloadURL string
}

func FindLimitable(
	ctx context.Context,
	devsyConfig *config.Config,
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
	runtime, err := NewWorkspaceRuntime(devsyConfig, client, "")
	if err != nil {
		return found, err
	}
	details, err := runtime.FindRunning(
		ctx, devcontainer.GetRunnerIDFromWorkspace(client.WorkspaceConfig()),
		nil,
	)
	if err != nil {
		return found, fmt.Errorf("find the running workspace: %w", err)
	}
	found.Container = details.ID
	return found, nil
}
