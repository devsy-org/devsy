package tunnel

import (
	"testing"

	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

type forwardingClient struct {
	client2.WorkspaceClient
	git, docker bool
}

func (c forwardingClient) AgentInjectGitCredentials(provider.CLIOptions) bool { return c.git }

func (c forwardingClient) AgentInjectDockerCredentials(provider.CLIOptions) bool { return c.docker }

func TestCredentialForwardingHonoursProviderAndContext(t *testing.T) {
	devsyConfig := &config.Config{
		DefaultContext: "default",
		Contexts:       map[string]*config.ContextConfig{"default": {}},
	}

	git, docker := CredentialForwarding(devsyConfig, forwardingClient{git: false, docker: true})
	assert.False(t, git)
	assert.True(t, docker)

	devsyConfig.Contexts["default"].Options = map[string]config.OptionValue{
		config.ContextOptionSSHInjectDockerCredentials: {Value: config.BoolFalse},
	}
	git, docker = CredentialForwarding(devsyConfig, forwardingClient{git: true, docker: true})
	assert.True(t, git)
	assert.False(t, docker)
}
