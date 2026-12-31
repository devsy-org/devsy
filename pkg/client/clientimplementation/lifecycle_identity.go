package clientimplementation

import (
	"errors"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

var errLifecycleIdentity = errors.New("resolve workspace container identity")

func (s *workspaceClient) lifecycleAgentInfo() (*provider.AgentWorkspaceInfo, error) {
	result := s.lastWorkspaceResult()
	info := s.agentInfoWithResult(provider.CLIOptions{}, result)
	if !localDockerWorkspace(info) {
		return info, nil
	}
	labels, err := agent.ReadWorkspaceIDLabels(info.Workspace, info.Agent.DataPath)
	if err != nil {
		return nil, err
	}
	if len(labels) == 0 {
		return info, nil
	}
	if result == nil || result.ContainerDetails == nil || result.ContainerDetails.ID == "" {
		return nil, errors.New("workspace has no saved container result; run workspace up first")
	}
	info.ExecIDLabels = labels
	info.LifecycleContainerID = result.ContainerDetails.ID
	return info, nil
}

func localDockerWorkspace(info *provider.AgentWorkspaceInfo) bool {
	return info.Agent.IsDockerDriver() && info.Agent.Local == config.BoolTrue &&
		info.Workspace.Source.Container == ""
}
