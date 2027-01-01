package clientimplementation

import (
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/config"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

var (
	errLifecycleIdentity = errors.New("resolve workspace container identity")
	ErrAttachmentStop    = errors.New("could not stop the attached Docker container")
)

func localAttachment(ws *provider.Workspace, cfg provider.ProviderAgentConfig) bool {
	return ws != nil && ws.Source.Container != "" &&
		cfg.IsDockerDriver() && cfg.Local == config.BoolTrue
}

func loadContainerIdentity(info *provider.AgentWorkspaceInfo, labels []string) error {
	ws := info.Workspace
	if ws == nil {
		return nil
	}
	result, err := provider.LoadWorkspaceResult(ws.Context, ws.ID)
	if localAttachment(ws, info.Agent) {
		if err != nil {
			return fmt.Errorf("load attached container result: %w", err)
		}
		return bindAttachment(info, result)
	}
	if err != nil {
		log.Debugf("load workspace result: %v", err)
	}
	if result == nil {
		return nil
	}
	info.LastDevContainerConfig = result.DevContainerConfigWithPath
	if len(labels) > 0 && result.ContainerDetails != nil {
		bindManagedContainer(info, result.ContainerDetails)
	}
	return nil
}

func bindManagedContainer(info *provider.AgentWorkspaceInfo, details *devconfig.ContainerDetails) {
	if agent.IsLocalDockerWorkspace(info) {
		info.LifecycleContainerID = details.ID
	}
}

func bindAttachment(info *provider.AgentWorkspaceInfo, result *devconfig.Result) error {
	if result == nil {
		id, err := agent.ReadInitialAttachment(info)
		info.AttachedContainerID = id
		return err
	}
	if result.ContainerDetails == nil || result.ContainerDetails.ID == "" {
		return errors.New("workspace has no saved container result; use a new workspace ID")
	}
	info.LastDevContainerConfig = result.DevContainerConfigWithPath
	info.LifecycleContainerID = result.ContainerDetails.ID
	info.AttachedContainerID = result.ContainerDetails.ID
	return nil
}

func (s *workspaceClient) lifecycleAgentInfo() (*provider.AgentWorkspaceInfo, error) {
	info := s.agentInfo(provider.CLIOptions{})
	if agent.IsLocalDockerWorkspace(info) {
		labels, err := agent.ReadWorkspaceIDLabels(info.Workspace, info.Agent.DataPath)
		if err != nil {
			return nil, err
		}
		info.ExecIDLabels = labels
	}
	if err := loadContainerIdentity(info, info.ExecIDLabels); err != nil {
		return nil, err
	}
	requiresID := len(info.ExecIDLabels) > 0 || localAttachment(info.Workspace, info.Agent)
	if requiresID && info.LifecycleContainerID == "" {
		return nil, errors.New("workspace has no saved container result; run workspace up first")
	}
	return info, nil
}
