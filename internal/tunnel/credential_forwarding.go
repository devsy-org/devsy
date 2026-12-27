package tunnel

import (
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func CredentialForwarding(
	devsyConfig *config.Config,
	workspaceClient client2.BaseWorkspaceClient,
) (git, docker bool) {
	git = devsyConfig.ContextOption(
		config.ContextOptionSSHInjectGitCredentials,
	) == config.BoolTrue
	docker = devsyConfig.ContextOption(
		config.ContextOptionSSHInjectDockerCredentials,
	) == config.BoolTrue

	if client, ok := workspaceClient.(client2.WorkspaceClient); ok {
		git = git && client.AgentInjectGitCredentials(provider.CLIOptions{})
		docker = docker && client.AgentInjectDockerCredentials(provider.CLIOptions{})
	}
	return git, docker
}
