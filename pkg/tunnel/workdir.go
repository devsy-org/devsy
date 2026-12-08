package tunnel

import (
	"path"
	"strconv"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func itoa(n int) string { return strconv.Itoa(n) }

// ResolveAgentConfig returns the workspace's agent config when the client
// exposes it, or a zero value otherwise.
func ResolveAgentConfig(workspaceClient client.BaseWorkspaceClient) provider.ProviderAgentConfig {
	full, ok := workspaceClient.(client.WorkspaceClient)
	if !ok {
		return provider.ProviderAgentConfig{}
	}
	_, agentInfo, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		log.Debugf("resolve agent info: %v", err)
		return provider.ProviderAgentConfig{}
	}

	return agentInfo.Agent
}

// ResolveWorkdir returns the container working directory: the explicit one,
// else the merged devcontainer workspace folder, else /workspaces/<name>.
func ResolveWorkdir(workdir string, workspaceClient client.BaseWorkspaceClient) string {
	if workdir != "" {
		return workdir
	}
	if folder := mergedWorkspaceFolder(workspaceClient); folder != "" {
		return folder
	}

	return path.Join("/workspaces", workspaceClient.Workspace())
}

func mergedWorkspaceFolder(workspaceClient client.BaseWorkspaceClient) string {
	workspaceConfig := workspaceClient.WorkspaceConfig()
	if workspaceConfig == nil || workspaceConfig.Context == "" || workspaceConfig.ID == "" {
		return ""
	}
	result, err := provider.LoadWorkspaceResult(workspaceConfig.Context, workspaceConfig.ID)
	if err != nil {
		log.Warnf("error loading workspace result for workdir resolution: %v", err)
		return ""
	}
	if result == nil || result.MergedConfig == nil {
		return ""
	}

	return result.MergedConfig.WorkspaceFolder
}
