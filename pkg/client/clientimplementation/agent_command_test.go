package clientimplementation

import (
	"log/slog"
	"testing"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/stretchr/testify/assert"
)

func TestBuildAgentCommandForwardsLogLevel(t *testing.T) {
	log.InitTestObserved(t, slog.LevelDebug)
	got := buildAgentCommand(agentPathClient{path: "/agent"}, "up", "info")
	assert.Contains(t, got, "--log-level debug")
	assert.NotContains(t, got, "--debug")
}

type agentPathClient struct {
	client.WorkspaceClient
	path string
}

func (c agentPathClient) AgentPath() string { return c.path }
