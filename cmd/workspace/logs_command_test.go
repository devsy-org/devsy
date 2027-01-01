package workspace

import (
	"testing"

	clientpkg "github.com/devsy-org/devsy/pkg/client"
	"github.com/stretchr/testify/assert"
)

type logsCommandClient struct {
	clientpkg.WorkspaceClient
}

func (logsCommandClient) AgentPath() string { return "/opt/devsy" }

func (logsCommandClient) Context() string { return testContext }

func (logsCommandClient) Workspace() string { return "attached" }

func TestLogsAgentCommandNamesRecordedContainer(t *testing.T) {
	base := "/opt/devsy internal agent workspace logs --context " + testContext + " --id attached"
	assert.Equal(t, base, logsAgentCommand(logsCommandClient{}, ""))
	assert.Equal(t, base+" --container-id recorded",
		logsAgentCommand(logsCommandClient{}, "recorded"))
}
